package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/govengers/auth"
	authginadapter "github.com/govengers/auth/ginadapter"
	authprometheus "github.com/govengers/auth/prometheusadapter"
	"github.com/govengers/livewire"
	"github.com/govengers/livewire/prometheusadapter"
	"github.com/govengers/mail"
	"github.com/govengers/mail/smtp"
	"github.com/govengers/telemetry/health"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/errgroup"
	"k8s.io/client-go/dynamic"
	k8s "k8s.io/client-go/kubernetes"

	"github.com/go-cryo/cryo/internal/authentication"
	"github.com/go-cryo/cryo/internal/client/restic"
	"github.com/go-cryo/cryo/internal/client/workload"
	"github.com/go-cryo/cryo/internal/controller"
	"github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/livewireadapter"
	"github.com/go-cryo/cryo/internal/model"
	"github.com/go-cryo/cryo/internal/repository"
	"github.com/go-cryo/cryo/internal/server"
	"github.com/go-cryo/cryo/internal/service"
)

const (
	// drainDelay keeps serving after SIGTERM until endpoints and load balancers dropped the pod.
	drainDelay = 5 * time.Second
	// engineCloseTimeout bounds the close of the sockets (1001) after the HTTP server drained.
	engineCloseTimeout = 10 * time.Second
)

// resticClient runs the restic commands the repository service needs; restic.Client in production.
type resticClient interface {
	Probe(ctx context.Context, repository *model.ResticRepository) (restic.ProbeResult, error)
	Init(ctx context.Context, repository *model.ResticRepository) error
	Check(ctx context.Context, repository *model.ResticRepository) (*model.RepositoryStatus, error)
	Snapshots(ctx context.Context, repository *model.ResticRepository) ([]*model.Snapshot, error)
	Browse(ctx context.Context, repository *model.ResticRepository, snapshotID, directory string) (*model.SnapshotDirectory, error)
}

// applicationOptions are what the application is built from: the configuration and the outside world.
type applicationOptions struct {
	configuration *Configuration
	emitter       wideevent.Emitter
	registry      prometheus.Registerer
	clientSet     k8s.Interface
	dynamicClient dynamic.Interface
	restic        resticClient
	ping          func(ctx context.Context) error // a cheap apiserver call, for readiness
	now           func() time.Time                // the clock of the next runs; nil is time.Now
}

// application is the controller built in order: informers, repositories, services, authentication,
// livewire engine, server. start runs its background work, serve the HTTP server on top.
type application struct {
	watches        *kubernetes.Informers
	namespace      string // the watched namespace; empty is every namespace
	scheduler      *service.ScheduleService
	backupRuns     *service.BackupRunService
	alerts         *service.AlertService // nil without SMTP_HOST
	authentication *authentication.Authentication
	idempotency    *livewireadapter.IdempotencyStore
	runs           *repository.BackupRunRepository // the active runs, which the change feed cannot see
	engine         *livewire.Engine
	server         *server.Server
}

// providers are the Kubernetes-backed stores and the restic client the services work with.
type providers struct {
	host       *repository.HostRepository
	repository *repository.ResticRepositoryRepository
	backupJob  *repository.BackupJobRepository
	settings   *repository.SettingsRepository
	runStore   *repository.BackupRunRepository
	restic     resticClient
	// reportRepository tells the change feed of a repository's changed initialization state
	reportRepository func(namespace, name string)
}

// serviceLayer is the business logic the API calls.
type serviceLayer struct {
	hosts        *service.HostService
	repositories *service.ResticRepositoryService
	settings     *service.SettingsService
	backupJobs   *service.BackupJobService
}

func newApplication(ctx context.Context, options *applicationOptions) (*application, error) {
	configuration := options.configuration
	watches, err := kubernetes.NewInformers(&kubernetes.InformersOptions{
		ClientSet: options.clientSet,
		Namespace: configuration.TargetNamespace,
		Emitter:   options.emitter,
	})
	if err != nil {
		return nil, fmt.Errorf("create informers: %w", err)
	}
	// The change feed re-runs the live reads on every change the informers see, and on the backup runs
	// the run repository reports.
	feed, err := livewireadapter.NewChangeFeed(&livewireadapter.ChangeFeedOptions{Informers: watches})
	if err != nil {
		return nil, fmt.Errorf("create change feed: %w", err)
	}
	stores, err := newProviders(options.clientSet, configuration.TargetNamespace, options.restic, feed)
	if err != nil {
		return nil, err
	}
	probes, err := newProbes(options.emitter, kubernetesReady(watches, options.ping))
	if err != nil {
		return nil, err
	}

	app := &application{watches: watches, namespace: configuration.TargetNamespace, idempotency: livewireadapter.NewIdempotencyStore(), runs: stores.runStore}
	services, err := app.newBackupServices(options, stores)
	if err != nil {
		return nil, err
	}

	// The informers' first list schedules every job and probes every repository.
	if err := watchChanges(watches, services, app.scheduler); err != nil {
		return nil, err
	}

	if app.authentication, err = newAuthentication(ctx, options); err != nil {
		return nil, err
	}
	if app.engine, err = newEngine(options, services, app.authentication, feed, app.idempotency); err != nil {
		return nil, err
	}
	app.server, err = server.NewServer(&server.Options{
		ServiceVersion:    version,
		DevMode:           configuration.DevMode,
		Port:              configuration.Port,
		HealthEndpoint:    configuration.HealthEndpoint,
		Emitter:           options.emitter,
		LogUIRequests:     slices.Contains(configuration.AccessLogs, "ui"),
		DrainDelay:        drainDelay,
		Health:            probes,
		MetricsRegisterer: options.registry,
		Engine:            app.engine,
		Authentication:    app.authentication,
	})
	if err != nil {
		return nil, fmt.Errorf("create server: %w", err)
	}
	return app, nil
}

// newBackupServices builds the alerting (with SMTP_HOST), the backup runs, the schedule and the services
// the API calls.
func (a *application) newBackupServices(options *applicationOptions, stores *providers) (*serviceLayer, error) {
	var onRunFailed func(job *model.BackupJob, run *model.BackupRun)
	var err error
	if options.configuration.SMTPHost != "" { // alert mails are off without SMTP_HOST
		if a.alerts, err = newAlertService(options.configuration, stores, options.emitter); err != nil {
			return nil, err
		}
		onRunFailed = a.alerts.RunFailed
	}
	if a.backupRuns, err = newBackupRunService(options, stores, onRunFailed); err != nil {
		return nil, err
	}
	a.scheduler, err = service.NewScheduleService(&service.ScheduleServiceOptions{
		BackupJobs: stores.backupJob,
		Runner:     a.backupRuns,
		Emitter:    options.emitter,
	})
	if err != nil {
		return nil, fmt.Errorf("create schedule service: %w", err)
	}
	return newServices(options, stores, a.scheduler, a.backupRuns)
}

// start runs the background work until ctx ends: the informers, the schedule and its reconcile, the
// adoption of the runs a controller before left and the cleanup of abandoned PVCs, the engine (change
// feed and ticks), the OIDC discovery, the idempotency sweep and the overdue alerts. The group's Wait
// returns once all of them stopped; the first error of one cancels the group's context.
func (a *application) start(ctx context.Context) (*errgroup.Group, context.Context) {
	group, groupContext := errgroup.WithContext(ctx)
	a.watches.Start(groupContext)
	a.scheduler.Start()
	group.Go(server.Recovering(func() error {
		a.backupRuns.Run(groupContext, a.namespace)
		return nil
	}))
	group.Go(server.Recovering(func() error {
		if a.watches.WaitForSync(groupContext) {
			a.scheduler.Run(groupContext)
		}
		return nil
	}))
	group.Go(server.Recovering(func() error { return a.engine.Run(groupContext) }))
	group.Go(server.Recovering(func() error { return a.authentication.Run(groupContext) }))
	group.Go(server.Recovering(func() error { return a.idempotency.Run(groupContext) }))
	if a.alerts != nil {
		group.Go(server.Recovering(func() error { a.alerts.Run(groupContext); return nil }))
	}
	return group, groupContext
}

// serve runs the application until ctx ends, then drains the HTTP server, closes the sockets (1001) and
// stops the schedule. Backups that already started keep their Kubernetes Jobs.
func (a *application) serve(ctx context.Context) error {
	backgroundContext, stopBackground := context.WithCancel(ctx)
	defer stopBackground()
	group, groupContext := a.start(backgroundContext)

	serveError := a.server.Run(groupContext) // a background failure takes the server down with it
	closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), engineCloseTimeout)
	defer cancel()
	closeError := a.engine.Close(closing)
	a.scheduler.Stop()
	stopBackground()
	return errors.Join(serveError, closeError, group.Wait())
}

// newProviders builds the repositories; the state they keep in memory (the active runs, the
// repositories' initialization) is reported to feed, which no informer tells of it.
func newProviders(clientSet k8s.Interface, namespace string, resticCLI resticClient, feed *livewireadapter.ChangeFeed) (*providers, error) {
	onActiveRun := func(namespace, runName string) {
		feed.Report(string(kubernetes.ResourceBackupRuns), namespace+"/"+runName)
	}
	hosts, err := repository.NewHostRepository(&repository.HostRepositoryOptions{ClientSet: clientSet, Namespace: namespace})
	if err != nil {
		return nil, fmt.Errorf("create host repository: %w", err)
	}
	resticRepositories, err := repository.NewResticRepositoryRepository(&repository.ResticRepositoryRepositoryOptions{
		ClientSet: clientSet,
		Namespace: namespace,
		Hosts:     hosts,
	})
	if err != nil {
		return nil, fmt.Errorf("create restic repository repository: %w", err)
	}
	backupJobs, err := repository.NewBackupJobRepository(&repository.BackupJobRepositoryOptions{ClientSet: clientSet, Namespace: namespace})
	if err != nil {
		return nil, fmt.Errorf("create backup job repository: %w", err)
	}
	backupRuns, err := repository.NewBackupRunRepository(&repository.BackupRunRepositoryOptions{ClientSet: clientSet, OnActiveChange: onActiveRun})
	if err != nil {
		return nil, fmt.Errorf("create backup run repository: %w", err)
	}
	settingsRepository, err := repository.NewSettingsRepository(&repository.SettingsRepositoryOptions{ClientSet: clientSet, Namespace: namespace})
	if err != nil {
		return nil, fmt.Errorf("create settings repository: %w", err)
	}
	return &providers{
		host:       hosts,
		repository: resticRepositories,
		backupJob:  backupJobs,
		settings:   settingsRepository,
		runStore:   backupRuns,
		restic:     resticCLI,
		reportRepository: func(namespace, name string) {
			feed.Report(string(kubernetes.ResourceRepositories), namespace+"/"+name)
		},
	}, nil
}

// newProbes builds the liveness and readiness probes; ready is the readiness check (LAY-004).
func newProbes(emitter wideevent.Emitter, ready health.Check) (*health.Health, error) {
	probes, err := health.New(&health.Options{
		Checks: map[string]health.Check{"kubernetes": ready},
		OnCheckFailure: func(name string, err error) {
			wideevent.Begin(emitter, "readiness.check").String("check", name).Failure(err).Emit()
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create health probes: %w", err)
	}
	return probes, nil
}

// kubernetesReady is the readiness check: the informers delivered their first list and the apiserver
// answers.
func kubernetesReady(watches *kubernetes.Informers, ping func(ctx context.Context) error) health.Check {
	return func(ctx context.Context) error {
		if !watches.Synced() {
			return errors.New("informers have not synced yet")
		}
		return ping(ctx)
	}
}

// newBackupRunService builds what executes the backups: the workload client and the run service.
func newBackupRunService(options *applicationOptions, stores *providers, onRunFailed func(job *model.BackupJob, run *model.BackupRun)) (*service.BackupRunService, error) {
	workloads, err := workload.New(&workload.Options{ClientSet: options.clientSet, DynamicClient: options.dynamicClient})
	if err != nil {
		return nil, fmt.Errorf("create workload client: %w", err)
	}
	backupRuns, err := service.NewBackupRunService(&service.BackupRunServiceOptions{
		BackupJobs:          stores.backupJob,
		Repositories:        stores.repository,
		Runs:                stores.runStore,
		Workloads:           workloads,
		Settings:            stores.settings,
		Emitter:             options.emitter,
		MetricsRegisterer:   options.registry,
		PostgresBackupImage: options.configuration.PostgresBackupImage,
		S3BackupImage:       options.configuration.S3BackupImage,
		PVCBackupImage:      options.configuration.PVCBackupImage,
		OnRunFailed:         onRunFailed,
	})
	if err != nil {
		return nil, fmt.Errorf("create backup run service: %w", err)
	}
	return backupRuns, nil
}

// newAlertService mails failed runs (its RunFailed hook) and overdue jobs (its Run loop).
func newAlertService(configuration *Configuration, stores *providers, emitter wideevent.Emitter) (*service.AlertService, error) {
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
		Settings:      stores.settings,
		OverdueAfter:  time.Duration(configuration.AlertOverdueHours) * time.Hour,
		Emitter:       emitter,
	})
	if err != nil {
		return nil, fmt.Errorf("create alert service: %w", err)
	}
	log.Info().Strs("to", configuration.AlertEmailTo).Msg("alert mails enabled")
	return alerts, nil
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
// that appears or changes, or whose host does, is initialized when restic finds nothing there.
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
	if err := watches.Watch(kubernetes.ResourceRepositories, kubernetes.Handlers{OnAdd: initialize, OnUpdate: initialize}); err != nil {
		return err
	}
	// A host that appears lets the repositories waiting for it initialize; a changed host re-probes all of
	// its repositories at the new URL or with the new credentials.
	return watches.Watch(kubernetes.ResourceHosts, kubernetes.Handlers{
		OnAdd: func(namespace, name string) {
			services.repositories.InitializeWaitingRepositories(context.Background(), namespace, name)
		},
		OnUpdate: func(namespace, name string) {
			services.repositories.InitializeHostRepositories(context.Background(), namespace, name)
		},
	})
}

func newServices(options *applicationOptions, stores *providers, backupScheduler *service.ScheduleService, backupRuns *service.BackupRunService) (*serviceLayer, error) {
	hosts, err := service.NewHostService(&service.HostServiceOptions{Hosts: stores.host, Repositories: stores.repository})
	if err != nil {
		return nil, fmt.Errorf("create host service: %w", err)
	}
	resticRepositories, err := service.NewResticRepositoryService(&service.ResticRepositoryServiceOptions{
		Repositories:           stores.repository,
		Restic:                 stores.restic,
		Emitter:                options.emitter,
		OnInitializationChange: stores.reportRepository,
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
		Now:        options.now,
	})
	if err != nil {
		return nil, fmt.Errorf("create backup job service: %w", err)
	}
	return &serviceLayer{hosts: hosts, repositories: resticRepositories, settings: settings, backupJobs: backupJobs}, nil
}

// newAuthentication builds the logins that are on: the password login on the user Secrets (creating
// the admin on first start) and the OIDC login, on sessions encrypted with the key Secret's key. With
// both off every request acts as the anonymous operator.
func newAuthentication(ctx context.Context, options *applicationOptions) (*authentication.Authentication, error) {
	configuration := options.configuration
	if !configuration.BasicAuthEnabled && !configuration.OIDCEnabled {
		return authentication.New(&authentication.Options{})
	}
	outcomes, err := authprometheus.New(&authprometheus.Options{Registerer: options.registry, Namespace: "cryo"})
	if err != nil {
		return nil, fmt.Errorf("create authentication metrics: %w", err)
	}
	authenticationOptions := &authentication.Options{
		PasswordEnabled: configuration.BasicAuthEnabled,
		InsecureCookie:  configuration.DevMode,
		Emitter:         options.emitter,
		Observer: func(ctx context.Context, outcome auth.Outcome) {
			authginadapter.Observe(ctx, outcome)
			outcomes.Observe(ctx, outcome)
		},
	}
	if configuration.BasicAuthEnabled {
		if authenticationOptions.Users, err = newUsers(ctx, options); err != nil {
			return nil, err
		}
	}
	if configuration.OIDCEnabled {
		authenticationOptions.OIDC = &authentication.OIDCOptions{
			Issuer:              configuration.OIDCIssuer,
			ClientID:            configuration.OIDCClientID,
			ClientSecret:        configuration.OIDCClientSecret,
			RedirectURI:         configuration.OIDCRedirectURI,
			Scopes:              configuration.OIDCScopes,
			Role:                configuration.OIDCRole,
			RolePath:            configuration.OIDCRolePath,
			AllowedEmailDomains: configuration.OIDCEmailDomains,
		}
	}
	sessionKeys, err := repository.NewSessionKeyRepository(&repository.SessionKeyRepositoryOptions{
		ClientSet:  options.clientSet,
		Namespace:  configuration.TargetNamespace,
		SecretName: configuration.SessionSecretName,
	})
	if err != nil {
		return nil, fmt.Errorf("create session key repository: %w", err)
	}
	if authenticationOptions.EncryptionKey, err = sessionKeys.EncryptionKey(ctx); err != nil {
		return nil, fmt.Errorf("read the session encryption key: %w", err)
	}
	authenticator, err := authentication.New(authenticationOptions)
	if err != nil {
		return nil, fmt.Errorf("create authentication: %w", err)
	}
	if configuration.OIDCEnabled {
		if err := options.registry.Register(oidcReadyGauge(authenticator)); err != nil {
			return nil, fmt.Errorf("register cryo_oidc_provider_ready: %w", err)
		}
	}
	return authenticator, nil
}

// newUsers is the password login's user store; it creates the admin on the first start and logs where its
// password is.
func newUsers(ctx context.Context, options *applicationOptions) (*repository.UserRepository, error) {
	configuration := options.configuration
	users, err := repository.NewUserRepository(&repository.UserRepositoryOptions{ClientSet: options.clientSet, Namespace: configuration.TargetNamespace})
	if err != nil {
		return nil, fmt.Errorf("create user repository: %w", err)
	}
	created, err := authentication.EnsureAdmin(ctx, users, configuration.AdminUsername, configuration.AdminSecretName)
	if err != nil {
		return nil, err
	}
	if created {
		log.Info().Str("username", configuration.AdminUsername).
			Msgf("created the admin user; its password: kubectl get secret %s -o jsonpath='{.data.PASSWORD}' | base64 -d", configuration.AdminSecretName)
	}
	return users, nil
}

// oidcReadyGauge is cryo_oidc_provider_ready: 1 once the OIDC discovery succeeded, 0 before.
func oidcReadyGauge(authenticator *authentication.Authentication) prometheus.GaugeFunc {
	return prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: "cryo",
		Name:      "oidc_provider_ready",
		Help:      "1 once the OIDC discovery succeeded and the OIDC login serves, 0 before.",
	}, func() float64 {
		if authenticator.OIDCReady() {
			return 1
		}
		return 0
	})
}

// newEngine declares the API on the services and builds the livewire engine on the Kubernetes adapters,
// with the authentication as the sockets' identity source. Sockets are accepted from the page's own
// host only.
func newEngine(
	options *applicationOptions,
	services *serviceLayer,
	identities livewire.IdentitySource,
	feed livewire.ChangeFeed,
	idempotency livewire.IdempotencyStore,
) (*livewire.Engine, error) {
	metrics, err := prometheusadapter.New(&prometheusadapter.Options{Registerer: options.registry, Namespace: "cryo"})
	if err != nil {
		return nil, fmt.Errorf("create livewire metrics: %w", err)
	}
	registry, err := controller.Declare(&controller.Options{
		Hosts:        services.hosts,
		Repositories: services.repositories,
		BackupJobs:   services.backupJobs,
		Settings:     services.settings,
		Observer:     server.NewObserver(metrics),
		StartUnit:    server.NewUnitStarter(options.emitter),
	})
	if err != nil {
		return nil, fmt.Errorf("declare the API: %w", err)
	}
	engine, err := livewire.NewEngine(&livewire.EngineOptions{
		Registry:         registry,
		ChangeFeed:       feed,
		IdentitySource:   identities,
		Transactor:       livewireadapter.NewTransactor(),
		IdempotencyStore: idempotency,
		SameHostOnly:     true,
	})
	if err != nil {
		return nil, fmt.Errorf("create livewire engine: %w", err)
	}
	return engine, nil
}
