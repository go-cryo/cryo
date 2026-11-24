package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/govengers/config/v2"
	"github.com/govengers/mail"
	"github.com/govengers/mail/smtp"
	"github.com/govengers/telemetry"
	"github.com/govengers/telemetry/health"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/rs/zerolog/pkgerrors"
	"k8s.io/client-go/dynamic"

	"github.com/go-cryo/cryo/internal/auth"
	"github.com/go-cryo/cryo/internal/client/restic"
	"github.com/go-cryo/cryo/internal/client/workload"
	"github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/model"
	"github.com/go-cryo/cryo/internal/repository"
	"github.com/go-cryo/cryo/internal/server"
	"github.com/go-cryo/cryo/internal/service"
)

var version = "development"

const (
	// apiBaseURL is the only accepted API_BASE_URL: the UI is built against it.
	apiBaseURL = "/api/v1"
	// oidcCallbackPath is where the identity provider sends the user back; OIDC_REDIRECT_URI ends with it.
	oidcCallbackPath = "/auth/oidc/callback"
	// drainDelay keeps serving after SIGTERM until endpoints and load balancers dropped the pod.
	drainDelay = 5 * time.Second
	// metricsShutdownTimeout bounds the metrics server's shutdown after the API server drained.
	metricsShutdownTimeout = 5 * time.Second
)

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
	SessionSecretName   string
	SMTPHost            string
	SMTPPort            int
	SMTPUsername        string
	SMTPPassword        string
	AlertEmailFrom      string
	AlertEmailTo        []string
	AlertSubjectPrefix  string
	AlertOverdueHours   int
}

// providers are the Kubernetes-backed stores and the restic wrapper the controller works with.
type providers struct {
	host       *repository.HostRepository
	repository *repository.ResticRepositoryRepository
	backupJob  *repository.BackupJobRepository
	settings   *repository.SettingsRepository
	runStore   *repository.BackupRunRepository
	restic     *restic.Client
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
	kubernetesClient, watches, err := newKubernetes(configuration, emitter)
	if err != nil {
		return err
	}
	stores, err := newProviders(kubernetesClient, configuration.TargetNamespace)
	if err != nil {
		return err
	}
	signals, err := newObservability(configuration, emitter, kubernetesReady(kubernetesClient, watches))
	if err != nil {
		return err
	}

	var onRunFailed func(job *model.BackupJob, run *model.BackupRun)
	if configuration.SMTPHost != "" { // alert mails are off without SMTP_HOST
		if onRunFailed, err = startAlerting(ctx, configuration, stores, emitter); err != nil {
			return err
		}
	}
	backupRuns, err := newBackupRunService(configuration, kubernetesClient, stores, signals, onRunFailed)
	if err != nil {
		return err
	}
	backupScheduler, err := service.NewScheduleService(&service.ScheduleServiceOptions{
		BackupJobs: stores.backupJob,
		Runner:     backupRuns,
		Emitter:    emitter,
	})
	if err != nil {
		return fmt.Errorf("create schedule service: %w", err)
	}
	services, err := newServices(stores, emitter, backupScheduler, backupRuns)
	if err != nil {
		return err
	}

	// The informers' first list schedules every job and probes every repository.
	if err := watchChanges(watches, services, backupScheduler); err != nil {
		return err
	}
	watches.Start(ctx)
	backupScheduler.Start()

	apiServer, err := newServer(configuration, signals, kubernetesClient, services)
	if err != nil {
		return err
	}
	return serveUntilShutdown(ctx, apiServer, signals.metricsServer, backupScheduler)
}

// serveUntilShutdown serves the API and the metrics until SIGTERM, then drains the API server, stops
// the scheduler and the metrics server. Backups that already started keep their Kubernetes Jobs.
func serveUntilShutdown(ctx context.Context, apiServer *server.Server, metricsServer *http.Server, backupScheduler *service.ScheduleService) error {
	serverContext, stopServer := context.WithCancel(ctx)
	defer stopServer()
	metricsErrors := make(chan error, 1)
	go func() {
		metricsErrors <- server.Recovering(metricsServer.ListenAndServe)()
		stopServer() // a metrics listener that fails takes the API server down with it
	}()

	log.Info().Msg("controller started")
	serveError := apiServer.Run(serverContext)
	backupScheduler.Stop()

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
	if err := configuration.validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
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
		config.String("API_BASE_URL").Default(apiBaseURL).Into(&configuration.APIBaseURL),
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
	if c.APIBaseURL != apiBaseURL {
		problems = append(problems, fmt.Errorf("API_BASE_URL must be %s, the path the UI is built against", apiBaseURL))
	}
	if c.SMTPHost != "" && (c.AlertEmailFrom == "" || len(c.AlertEmailTo) == 0) {
		problems = append(problems, errors.New("SMTP_HOST is set but ALERT_EMAIL_FROM or ALERT_EMAIL_TO is empty"))
	}
	if c.OIDCEnabled && !strings.HasSuffix(c.OIDCRedirectURI, oidcCallbackPath) {
		problems = append(problems, fmt.Errorf("OIDC_REDIRECT_URI must end with %s", oidcCallbackPath))
	}
	return errors.Join(problems...)
}

func dotEnvReadable() bool {
	file, err := os.Open(".env")
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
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

// observability holds what the controller reports through: the wide event emitter, the metrics
// registry with its internal server, and the health probes.
type observability struct {
	emitter       wideevent.Emitter
	registry      *prometheus.Registry
	metricsServer *http.Server
	probes        *health.Health
}

// newObservability builds the metrics registry and server on METRICS_PORT (MET-001, MET-002) and the
// probes, whose readiness is ready (LAY-004).
func newObservability(configuration *Configuration, emitter wideevent.Emitter, ready health.Check) (*observability, error) {
	registry := telemetry.NewRegistry()
	metricsServer, err := telemetry.NewMetricsServer(&telemetry.MetricsServerOptions{
		Registry: registry,
		Address:  fmt.Sprintf(":%d", configuration.MetricsPort),
	})
	if err != nil {
		return nil, fmt.Errorf("create metrics server: %w", err)
	}
	probes, err := health.New(&health.Options{
		Checks: map[string]health.Check{"kubernetes": ready},
		OnCheckFailure: func(name string, err error) {
			wideevent.Begin(emitter, "readiness.check").String("check", name).Failure(err).Emit()
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create health probes: %w", err)
	}
	return &observability{emitter: emitter, registry: registry, metricsServer: metricsServer, probes: probes}, nil
}

// newKubernetes connects to the apiserver and builds the informers over the watched namespace.
func newKubernetes(configuration *Configuration, emitter wideevent.Emitter) (*kubernetes.Client, *kubernetes.Informers, error) {
	kubernetesClient, err := kubernetes.NewClient(&kubernetes.ClientOptions{KubeconfigPath: configuration.KubeconfigPath})
	if err != nil {
		return nil, nil, fmt.Errorf("create kubernetes client: %w", err)
	}
	watches, err := kubernetes.NewInformers(&kubernetes.InformersOptions{
		ClientSet: kubernetesClient.ClientSet,
		Namespace: configuration.TargetNamespace,
		Emitter:   emitter,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("create informers: %w", err)
	}
	return kubernetesClient, watches, nil
}

// kubernetesReady is the readiness check: the informers delivered their first list and the apiserver
// answers.
func kubernetesReady(kubernetesClient *kubernetes.Client, watches *kubernetes.Informers) health.Check {
	return func(ctx context.Context) error {
		if !watches.Synced() {
			return errors.New("informers have not synced yet")
		}
		return kubernetesClient.Ping(ctx)
	}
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

func newProviders(kubernetesClient *kubernetes.Client, namespace string) (*providers, error) {
	hosts, err := repository.NewHostRepository(&repository.HostRepositoryOptions{ClientSet: kubernetesClient.ClientSet, Namespace: namespace})
	if err != nil {
		return nil, fmt.Errorf("create host repository: %w", err)
	}
	resticRepositories, err := repository.NewResticRepositoryRepository(&repository.ResticRepositoryRepositoryOptions{
		ClientSet: kubernetesClient.ClientSet,
		Namespace: namespace,
		Hosts:     hosts,
	})
	if err != nil {
		return nil, fmt.Errorf("create restic repository repository: %w", err)
	}
	backupJobs, err := repository.NewBackupJobRepository(&repository.BackupJobRepositoryOptions{ClientSet: kubernetesClient.ClientSet, Namespace: namespace})
	if err != nil {
		return nil, fmt.Errorf("create backup job repository: %w", err)
	}
	backupRuns, err := repository.NewBackupRunRepository(&repository.BackupRunRepositoryOptions{ClientSet: kubernetesClient.ClientSet})
	if err != nil {
		return nil, fmt.Errorf("create backup run repository: %w", err)
	}
	settingsRepository, err := repository.NewSettingsRepository(&repository.SettingsRepositoryOptions{ClientSet: kubernetesClient.ClientSet, Namespace: namespace})
	if err != nil {
		return nil, fmt.Errorf("create settings repository: %w", err)
	}
	return &providers{
		host:       hosts,
		repository: resticRepositories,
		backupJob:  backupJobs,
		settings:   settingsRepository,
		runStore:   backupRuns,
		restic:     restic.New(),
	}, nil
}

// newBackupRunService builds what executes the backups: the workload client and the run service.
func newBackupRunService(
	configuration *Configuration,
	kubernetesClient *kubernetes.Client,
	stores *providers,
	signals *observability,
	onRunFailed func(job *model.BackupJob, run *model.BackupRun),
) (*service.BackupRunService, error) {
	dynamicClient, err := dynamic.NewForConfig(kubernetesClient.RestConfig)
	if err != nil {
		return nil, fmt.Errorf("create dynamic kubernetes client: %w", err)
	}
	workloads, err := workload.New(&workload.Options{ClientSet: kubernetesClient.ClientSet, DynamicClient: dynamicClient})
	if err != nil {
		return nil, fmt.Errorf("create workload client: %w", err)
	}
	backupRuns, err := service.NewBackupRunService(&service.BackupRunServiceOptions{
		Repositories:        stores.repository,
		Runs:                stores.runStore,
		Workloads:           workloads,
		Settings:            stores.settings,
		Emitter:             signals.emitter,
		MetricsRegisterer:   signals.registry,
		PostgresBackupImage: configuration.PostgresBackupImage,
		S3BackupImage:       configuration.S3BackupImage,
		PVCBackupImage:      configuration.PVCBackupImage,
		OnRunFailed:         onRunFailed,
	})
	if err != nil {
		return nil, fmt.Errorf("create backup run service: %w", err)
	}
	return backupRuns, nil
}

// startAlerting sends alert mails for overdue jobs and returns the hook that mails failed runs.
func startAlerting(
	ctx context.Context,
	configuration *Configuration,
	stores *providers,
	emitter wideevent.Emitter,
) (func(job *model.BackupJob, run *model.BackupRun), error) {
	mailer, err := newMailer(configuration)
	if err != nil {
		return nil, err
	}
	alerts, err := service.NewAlertService(&service.AlertServiceOptions{
		Mailer:        mailer,
		To:            configuration.AlertEmailTo,
		SubjectPrefix: configuration.AlertSubjectPrefix,
		BackupJobs:    stores.backupJob,
		Runs:          stores.runStore,
		OverdueAfter:  time.Duration(configuration.AlertOverdueHours) * time.Hour,
		Emitter:       emitter,
	})
	if err != nil {
		return nil, fmt.Errorf("create alert service: %w", err)
	}
	go func() {
		if err := server.Recovering(func() error { alerts.Run(ctx); return nil })(); err != nil {
			log.Error().Err(err).Msg("alerting stopped")
		}
	}()
	log.Info().Strs("to", configuration.AlertEmailTo).Msg("alert mails enabled")
	return alerts.RunFailed, nil
}

// newMailer sends plain-text mail over SMTP from ALERT_EMAIL_FROM.
func newMailer(configuration *Configuration) (*mail.Mailer, error) {
	transport, err := smtp.New(&smtp.Options{
		Host:     configuration.SMTPHost,
		Port:     configuration.SMTPPort,
		Security: smtpSecurity(configuration.SMTPPort),
		Username: configuration.SMTPUsername,
		Password: configuration.SMTPPassword,
	})
	if err != nil {
		return nil, fmt.Errorf("create smtp transport: %w", err)
	}
	mailer, err := mail.New(&mail.Options{Transport: transport, From: configuration.AlertEmailFrom})
	if err != nil {
		return nil, fmt.Errorf("create mailer: %w", err)
	}
	return mailer, nil
}

// smtpSecurity follows the port: 465 is TLS from the first byte, 25 a plain relay, every other port
// (587 above all) must offer STARTTLS.
func smtpSecurity(port int) smtp.Security {
	switch port {
	case 465:
		return smtp.SecurityTLS
	case 25:
		return smtp.SecurityNone
	default:
		return smtp.SecurityStartTLS
	}
}

// watchChanges keeps the schedule and the repositories in step with the cluster: a backup job
// ConfigMap that appears or changes is (re)scheduled, one that goes is unscheduled, and a repository
// that appears or changes is initialized when restic finds nothing there.
func watchChanges(watches *kubernetes.Informers, services *serviceLayer, backupScheduler *service.ScheduleService) error {
	syncJob := func(namespace, name string) { backupScheduler.SyncJob(context.Background(), namespace, name) }
	err := watches.Watch(kubernetes.ResourceBackupJobs, kubernetes.Handlers{
		OnAdd:    syncJob,
		OnUpdate: syncJob,
		OnDelete: backupScheduler.RemoveJob,
	})
	if err != nil {
		return err
	}
	initialize := func(namespace, name string) { services.repositories.Initialize(context.Background(), namespace, name) }
	return watches.Watch(kubernetes.ResourceRepositories, kubernetes.Handlers{OnAdd: initialize, OnUpdate: initialize})
}

// serviceLayer is the business logic the controllers call.
type serviceLayer struct {
	hosts        *service.HostService
	repositories *service.ResticRepositoryService
	settings     *service.SettingsService
	backupJobs   *service.BackupJobService
}

func newServices(stores *providers, emitter wideevent.Emitter, backupScheduler *service.ScheduleService, backupRuns *service.BackupRunService) (*serviceLayer, error) {
	hosts, err := service.NewHostService(&service.HostServiceOptions{Hosts: stores.host, Repositories: stores.repository})
	if err != nil {
		return nil, fmt.Errorf("create host service: %w", err)
	}
	resticRepositories, err := service.NewResticRepositoryService(&service.ResticRepositoryServiceOptions{
		Repositories: stores.repository,
		Restic:       stores.restic,
		Emitter:      emitter,
	})
	if err != nil {
		return nil, fmt.Errorf("create restic repository service: %w", err)
	}
	settings, err := service.NewSettingsService(&service.SettingsServiceOptions{Settings: stores.settings})
	if err != nil {
		return nil, fmt.Errorf("create settings service: %w", err)
	}
	backupJobs, err := service.NewBackupJobService(&service.BackupJobServiceOptions{
		BackupJobs: stores.backupJob,
		Runs:       stores.runStore,
		Schedule:   backupScheduler,
		Runner:     backupRuns,
	})
	if err != nil {
		return nil, fmt.Errorf("create backup job service: %w", err)
	}
	return &serviceLayer{hosts: hosts, repositories: resticRepositories, settings: settings, backupJobs: backupJobs}, nil
}

func newServer(
	configuration *Configuration,
	signals *observability,
	kubernetesClient *kubernetes.Client,
	services *serviceLayer,
) (*server.Server, error) {
	apiServer, err := server.NewServer(&server.ServerOptions{
		ServiceVersion:     version,
		DevMode:            configuration.DevMode,
		Port:               configuration.Port,
		Emitter:            signals.emitter,
		DrainDelay:         drainDelay,
		Health:             signals.probes,
		MetricsRegisterer:  signals.registry,
		LogUIRequests:      slices.Contains(configuration.AccessLogs, "ui"),
		ApiBaseUrl:         configuration.APIBaseURL,
		HealthEndpoint:     configuration.HealthEndpoint,
		HostProvider:       services.hosts,
		RepositoryProvider: services.repositories,
		BackupJobProvider:  services.backupJobs,
		SettingsProvider:   services.settings,
	})
	if err != nil {
		return nil, fmt.Errorf("create server: %w", err)
	}
	if err := registerAuthentication(configuration, kubernetesClient, apiServer); err != nil {
		return nil, err
	}
	if err := apiServer.RegisterRoutes(); err != nil {
		return nil, fmt.Errorf("register routes: %w", err)
	}
	return apiServer, nil
}

// registerAuthentication mounts the BasicAuth and OIDC handlers that are enabled; with neither the API is open.
func registerAuthentication(configuration *Configuration, kubernetesClient *kubernetes.Client, apiServer *server.Server) error {
	if !configuration.BasicAuthEnabled && !configuration.OIDCEnabled {
		return nil
	}
	sessionKeys, err := auth.EnsureSessionKeys(kubernetesClient.ClientSet, configuration.TargetNamespace, configuration.SessionSecretName)
	if err != nil {
		return fmt.Errorf("ensure session keys: %w", err)
	}
	if configuration.OIDCEnabled {
		oidcHandler, err := auth.NewOIDCHandler(apiServer.Engine, &auth.OIDCHandlerOptions{
			Issuer:       configuration.OIDCIssuer,
			ClientID:     configuration.OIDCClientID,
			ClientSecret: configuration.OIDCClientSecret,
			RedirectURI:  configuration.OIDCRedirectURI,
			Scopes:       configuration.OIDCScopes,
			Role:         configuration.OIDCRole,
			RolePath:     configuration.OIDCRolePath,
			SessionKeys:  sessionKeys,
			DevMode:      configuration.DevMode,
		})
		if err != nil {
			return fmt.Errorf("set up OIDC: %w", err)
		}
		apiServer.OidcHandler = oidcHandler
	}
	if configuration.BasicAuthEnabled {
		basicAuthHandler, err := auth.NewBasicAuthHandler(apiServer.Engine, kubernetesClient.ClientSet, configuration.TargetNamespace, &auth.BasicAuthHandlerOptions{
			AdminUsername:   configuration.AdminUsername,
			AdminSecretName: configuration.AdminSecretName,
			SessionKeys:     sessionKeys,
			DevMode:         configuration.DevMode,
			ApiBaseUrl:      configuration.APIBaseURL,
		})
		if err != nil {
			return fmt.Errorf("set up basic auth: %w", err)
		}
		apiServer.BasicAuthHandler = basicAuthHandler
	}
	return nil
}
