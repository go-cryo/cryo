package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/govengers/config/v2"
	"github.com/govengers/telemetry"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/rs/zerolog/pkgerrors"
	"k8s.io/client-go/dynamic"

	"github.com/go-cryo/cryo/internal/client/restic"
	"github.com/go-cryo/cryo/internal/controller"
	"github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/server"
)

var version = "development"

const (
	// metricsShutdownTimeout bounds the metrics server's shutdown after the API server drained.
	metricsShutdownTimeout = 5 * time.Second
)

// errInvalidConfiguration is a configuration that loaded but breaks a rule validate checks.
var errInvalidConfiguration = errors.New("invalid configuration")

// Configuration holds every environment value, loaded and validated once at startup (CFG-001, CFG-006).
type Configuration struct {
	DeploymentImageTag  string
	LogLevel            string
	AccessLogs          []string
	Port                int
	MetricsPort         int
	APIBaseURL          string
	HealthEndpoint      string
	DevMode             bool
	KubeconfigPath      string
	TargetNamespace     string
	PostgresBackupImage string
	S3BackupImage       string
	PVCBackupImage      string
	BasicAuthEnabled    bool
	OIDCEnabled         bool
	AdminUsername       string
	AdminSecretName     string
	OIDCIssuer          string
	OIDCClientID        string
	OIDCClientSecret    string
	OIDCRedirectURI     string
	OIDCScopes          []string
	OIDCRole            string
	OIDCRolePath        string
	OIDCEmailDomains    []string
	SessionSecretName   string
	SMTPHost            string
	SMTPPort            int
	SMTPUsername        string
	SMTPPassword        string
	AlertEmailFrom      string
	AlertEmailTo        []string
	AlertSubjectPrefix  string
	AlertOverdueHours   int
	// ResticEnvironment is NAME=value of every variable restic inherits that is set (restic.InheritedVariables).
	ResticEnvironment []string
}

func main() {
	if err := run(); err != nil {
		log.Fatal().Err(err).Msg("controller stopped")
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	configuration, err := loadConfiguration()
	if err != nil {
		return err
	}
	config.Print()
	setupLogging(configuration)

	emitter, err := newEmitter(configuration)
	if err != nil {
		return err
	}
	kubernetesClient, err := kubernetes.NewClient(&kubernetes.ClientOptions{KubeconfigPath: configuration.KubeconfigPath})
	if err != nil {
		return fmt.Errorf("create kubernetes client: %w", err)
	}
	dynamicClient, err := dynamic.NewForConfig(kubernetesClient.RestConfig)
	if err != nil {
		return fmt.Errorf("create dynamic kubernetes client: %w", err)
	}
	registry := telemetry.NewRegistry()
	metricsServer, err := telemetry.NewMetricsServer(&telemetry.MetricsServerOptions{
		Registry: registry,
		Address:  fmt.Sprintf(":%d", configuration.MetricsPort),
	})
	if err != nil {
		return fmt.Errorf("create metrics server: %w", err)
	}
	app, err := newApplication(ctx, &applicationOptions{
		configuration: configuration,
		emitter:       emitter,
		registry:      registry,
		clientSet:     kubernetesClient.ClientSet,
		dynamicClient: dynamicClient,
		restic:        restic.New(&restic.Options{Environment: configuration.ResticEnvironment}),
		ping:          kubernetesClient.Ping,
	})
	if err != nil {
		return err
	}
	return serveUntilShutdown(ctx, app, metricsServer)
}

// serveUntilShutdown serves the application and the metrics until SIGTERM, then stops the application
// and the metrics server. A metrics listener that fails takes the application down with it.
func serveUntilShutdown(ctx context.Context, app *application, metricsServer *http.Server) error {
	serveContext, stopServing := context.WithCancel(ctx)
	defer stopServing()
	metricsErrors := make(chan error, 1)
	go func() {
		metricsErrors <- server.Recovering(metricsServer.ListenAndServe)()
		stopServing()
	}()

	log.Info().Msg("controller started")
	serveError := app.serve(serveContext)

	shutdownContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), metricsShutdownTimeout)
	defer cancel()
	shutdownError := metricsServer.Shutdown(shutdownContext)
	metricsError := <-metricsErrors
	if errors.Is(metricsError, http.ErrServerClosed) {
		metricsError = nil
	}
	log.Info().Msg("controller stopped")
	return errors.Join(serveError, shutdownError, metricsError)
}

func loadConfiguration() (*Configuration, error) {
	configuration := &Configuration{}
	// config v2 fails on a .env it cannot read, as in a container whose user cannot search the working directory.
	options := &config.LoadConfigOptions{DisableDotEnv: !dotEnvReadable()}
	if err := config.LoadConfigWithOptions(configurationValues(configuration), options); err != nil {
		return nil, fmt.Errorf("load configuration: %w", err)
	}
	configuration.ResticEnvironment = resticEnvironment()
	if err := configuration.validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", errInvalidConfiguration, err)
	}
	return configuration, nil
}

func configurationValues(configuration *Configuration) []config.Value {
	return []config.Value{
		config.String("DEPLOYMENT_IMAGE_TAG").NotEmpty().Default(version).Into(&configuration.DeploymentImageTag),
		config.String("LOG_LEVEL").NotEmpty().Default("info").Into(&configuration.LogLevel),
		config.StringArray("ACCESS_LOGS").Default([]string{}).Into(&configuration.AccessLogs),
		config.Int("PORT").Default(8080).Into(&configuration.Port),
		config.Int("METRICS_PORT").Default(9090).Into(&configuration.MetricsPort),
		config.String("API_BASE_URL").Default(controller.BasePath).Into(&configuration.APIBaseURL),
		config.String("HEALTH_ENDPOINT").Default("/health").Into(&configuration.HealthEndpoint),
		config.Bool("DEV").Default(false).Into(&configuration.DevMode),
		config.String("KUBECONFIG_PATH").Default("").Into(&configuration.KubeconfigPath),
		config.String("TARGET_NAMESPACE").Default("").Into(&configuration.TargetNamespace),
		config.String("PSQL_BACKUP_IMAGE").Default("ghcr.io/go-cryo/cryo-psql:" + version).Into(&configuration.PostgresBackupImage),
		config.String("S3_BACKUP_IMAGE").Default("ghcr.io/go-cryo/cryo-s3:" + version).Into(&configuration.S3BackupImage),
		config.String("PVC_BACKUP_IMAGE").Default("ghcr.io/go-cryo/cryo-pvc:" + version).Into(&configuration.PVCBackupImage),
		config.Bool("AUTH_BASIC_ENABLED").Default(false).Into(&configuration.BasicAuthEnabled),
		config.Bool("AUTH_OIDC_ENABLED").Default(false).Into(&configuration.OIDCEnabled),
		config.String("AUTH_ADMIN_USERNAME").Default("admin").Into(&configuration.AdminUsername),
		config.String("AUTH_ADMIN_SECRET_NAME").Default("cryo-admin-credentials").Into(&configuration.AdminSecretName),
		config.String("OIDC_ISSUER").Default("").Into(&configuration.OIDCIssuer),
		config.String("OIDC_CLIENT_ID").Default("").Into(&configuration.OIDCClientID),
		config.String("OIDC_CLIENT_SECRET").Default("").Sensitive().Into(&configuration.OIDCClientSecret),
		config.String("OIDC_REDIRECT_URI").Default("").Into(&configuration.OIDCRedirectURI),
		config.StringArray("OIDC_SCOPES").Default([]string{"openid", "profile", "email"}).Into(&configuration.OIDCScopes),
		config.String("OIDC_ROLE").Default("").Into(&configuration.OIDCRole),
		config.String("OIDC_ROLE_PATH").Default("realm_access.roles").Into(&configuration.OIDCRolePath),
		config.StringArray("OIDC_ALLOWED_EMAIL_DOMAINS").Default([]string{}).Into(&configuration.OIDCEmailDomains),
		config.String("AUTH_SESSION_SECRET_NAME").Default("cryo-session-keys").Into(&configuration.SessionSecretName),
		// Alert mails, off while SMTP_HOST is empty
		config.String("SMTP_HOST").Default("").Into(&configuration.SMTPHost),
		config.Int("SMTP_PORT").Default(587).Into(&configuration.SMTPPort),
		config.String("SMTP_USERNAME").Default("").Into(&configuration.SMTPUsername),
		config.String("SMTP_PASSWORD").Default("").Sensitive().Into(&configuration.SMTPPassword),
		config.String("ALERT_EMAIL_FROM").Default("").Into(&configuration.AlertEmailFrom),
		config.StringArray("ALERT_EMAIL_TO").Default([]string{}).Into(&configuration.AlertEmailTo),
		config.String("ALERT_SUBJECT_PREFIX").Default("[cryo]").Into(&configuration.AlertSubjectPrefix),
		config.Int("ALERT_OVERDUE_HOURS").Default(6).Into(&configuration.AlertOverdueHours),
	}
}

// validate checks the rules that span several values or that the builders cannot express.
func (c *Configuration) validate() error {
	var problems []error
	if c.APIBaseURL != controller.BasePath { // the generated client and the UI are built against it
		problems = append(problems, fmt.Errorf("API_BASE_URL must be %s, the path the UI is built against", controller.BasePath))
	}
	alertingWithoutAddresses := c.SMTPHost != "" && (c.AlertEmailFrom == "" || len(c.AlertEmailTo) == 0)
	if alertingWithoutAddresses {
		problems = append(problems, errors.New("SMTP_HOST is set but ALERT_EMAIL_FROM or ALERT_EMAIL_TO is empty"))
	}
	return errors.Join(problems...)
}

// resticEnvironment is the controller's own value of every variable restic inherits that is set.
func resticEnvironment() []string {
	var variables []string
	for _, name := range restic.InheritedVariables() {
		if value, found := os.LookupEnv(name); found {
			variables = append(variables, name+"="+value)
		}
	}
	return variables
}

func dotEnvReadable() bool {
	file, err := os.Open(".env")
	if err != nil {
		return false
	}
	return file.Close() == nil // a read-only probe: closing can only fail on a broken descriptor
}

// logLevels maps LOG_LEVEL to zerolog; an unknown value means info.
var logLevels = map[string]zerolog.Level{
	"trace":   zerolog.TraceLevel,
	"debug":   zerolog.DebugLevel,
	"info":    zerolog.InfoLevel,
	"warn":    zerolog.WarnLevel,
	"warning": zerolog.WarnLevel,
	"err":     zerolog.ErrorLevel,
	"error":   zerolog.ErrorLevel,
}

// setupLogging configures zerolog for the lifecycle lines and the packages that still log with it.
func setupLogging(configuration *Configuration) {
	level, known := logLevels[configuration.LogLevel]
	if !known {
		level = zerolog.InfoLevel
	}
	zerolog.SetGlobalLevel(level)

	const timeLayout = "2006-01-02T15:04:05.000Z07:00"
	zerolog.TimeFieldFormat = timeLayout
	zerolog.ErrorStackMarshaler = pkgerrors.MarshalStack
	logger := log.Logger
	if configuration.DevMode {
		logger = logger.Output(zerolog.ConsoleWriter{Out: os.Stdout, TimeFormat: timeLayout})
	}
	log.Logger = logger.With().Caller().Logger()
}

// newEmitter writes wide events as JSON lines, or as readable blocks in development (LOG-013).
func newEmitter(configuration *Configuration) (wideevent.Emitter, error) {
	if !configuration.DevMode {
		return wideevent.NewJSONEmitter(nil), nil
	}
	devEmitter, err := wideevent.NewDevEmitter(nil)
	if err != nil {
		return nil, fmt.Errorf("create dev emitter: %w", err)
	}
	return devEmitter, nil
}
