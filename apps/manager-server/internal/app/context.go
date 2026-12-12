package app

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/buildinfo"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	accountactionsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/accountaction"
	adminauthsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	apikeyaliassvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/apikeyalias"
	authfilesbanneddeletesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/authfilesbanneddelete"
	authfilesbatchsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/authfilesbatch"
	authfilesexportsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/authfilesexport"
	authfilesselecteddeletesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/authfilesselecteddelete"
	automationsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/automation"
	bootstrapsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/bootstrap"
	codexinspectionsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/codexinspection"
	collectorsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	credentiallistsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/credentiallist"
	credentialruntimesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/credentialruntime"
	dashboardsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/dashboard"
	managerconfigsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	modelpricesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/modelprice"
	monitoringsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/monitoring"
	panelsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/panel"
	proxysvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/proxy"
	proxyoverloadsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/proxyoverload"
	proxypoolstatesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/proxypoolstate"
	proxyreplacementsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/proxyreplacement"
	quotasnapshotsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/quotasnapshot"
	setupsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/setup"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/tokenacquisition"
	tokenrecoverysvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/tokenrecovery"
	updatechecksvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/updatecheck"
	usagesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

type AutomationRuntimeService interface {
	Reload(ctx context.Context) error
}

type QuotaCooldownRecoveryService interface {
	RecoverOwnedCooldown(ctx context.Context, authFileName string, authIndex string, provider string, expected *model.QuotaCooldownRecoveryExpectation) (bool, error)
}

type DatabaseMaintenanceStatusProvider interface {
	Snapshot() sqliterepo.WALMaintenanceSnapshot
}

type Context struct {
	UpdateCheckService *updatechecksvc.Service
	Config             config.Config
	Store              *store.Store
	Collector          *collector.Manager

	StartedAt int64
	ServiceID string
	Bootstrap bootstrapsvc.Result

	SetupService                       *setupsvc.Service
	AdminAuthService                   *adminauthsvc.Service
	ManagerConfigService               *managerconfigsvc.Service
	CollectorService                   *collectorsvc.Service
	UsageService                       *usagesvc.Service
	DashboardService                   *dashboardsvc.Service
	CodexInspectionService             *codexinspectionsvc.Service
	TokenRecoveryService               *tokenrecoverysvc.Service
	TokenRecoveryAutomaticSignal       *tokenrecoverysvc.AutomaticSignalGate
	CredentialRuntimeService           *credentialruntimesvc.Service
	CredentialListService              *credentiallistsvc.Service
	MonitoringService                  *monitoringsvc.Service
	QuotaSnapshotService               *quotasnapshotsvc.Service
	ModelPriceService                  *modelpricesvc.Service
	APIKeyAliasService                 *apikeyaliassvc.Service
	AccountActionService               *accountactionsvc.Service
	AccountProcessingPolicyService     *automationsvc.Service
	AuthFileMutationCoordinator        *cpaauthfiles.MutationCoordinator
	QuotaCooldownRecoveryService       QuotaCooldownRecoveryService
	ProxyService                       *proxysvc.Service
	ProxyOverloadService               *proxyoverloadsvc.Service
	ProxyReplacementService            *proxyreplacementsvc.Service
	AuthFileBatchUploadService         *authfilesbatchsvc.Service
	AuthFileExportService              *authfilesexportsvc.Service
	AccountBannedAuthFileDeleteService *authfilesbanneddeletesvc.Service
	SelectedAuthFileDeleteService      *authfilesselecteddeletesvc.Service
	PanelService                       *panelsvc.Service
	AutomationRuntimeService           AutomationRuntimeService
	DatabaseMaintenance                DatabaseMaintenanceStatusProvider
}

func FromExisting(
	cfg config.Config,
	st *store.Store,
	collectorManager *collector.Manager,
	startedAt int64,
	embeddedPanel fs.FS,
	modelPriceSyncURL *string,
	openRouterModelPriceSyncURL *string,
	serviceID string,
	automationRuntimeService ...AutomationRuntimeService,
) *Context {
	return fromExisting(
		cfg,
		st,
		collectorManager,
		startedAt,
		embeddedPanel,
		nil,
		modelPriceSyncURL,
		openRouterModelPriceSyncURL,
		serviceID,
		automationRuntimeService...,
	)
}

func FromExistingWithModelsDev(
	cfg config.Config,
	st *store.Store,
	collectorManager *collector.Manager,
	startedAt int64,
	embeddedPanel fs.FS,
	modelsDevModelPriceSyncURL *string,
	modelPriceSyncURL *string,
	openRouterModelPriceSyncURL *string,
	serviceID string,
	automationRuntimeService ...AutomationRuntimeService,
) *Context {
	return fromExisting(
		cfg,
		st,
		collectorManager,
		startedAt,
		embeddedPanel,
		modelsDevModelPriceSyncURL,
		modelPriceSyncURL,
		openRouterModelPriceSyncURL,
		serviceID,
		automationRuntimeService...,
	)
}

func fromExisting(
	cfg config.Config,
	st *store.Store,
	collectorManager *collector.Manager,
	startedAt int64,
	embeddedPanel fs.FS,
	modelsDevModelPriceSyncURL *string,
	modelPriceSyncURL *string,
	openRouterModelPriceSyncURL *string,
	serviceID string,
	automationRuntimeService ...AutomationRuntimeService,
) *Context {
	var runtimeService AutomationRuntimeService
	if len(automationRuntimeService) > 0 {
		runtimeService = automationRuntimeService[0]
	}
	collectorService := collectorsvc.New(collectorManager)
	managerConfigService := managerconfigsvc.New(cfg, st, collectorService)
	accountProcessingPolicyService := automationsvc.New(cfg, st)
	usageImportBaseDir := strings.TrimSpace(cfg.DataDir)
	if usageImportBaseDir == "" {
		usageImportBaseDir = filepath.Dir(cfg.DBPath)
	}
	usageArchiveDir := strings.TrimSpace(cfg.UsageArchiveDir)
	if usageArchiveDir == "" {
		usageArchiveDir = filepath.Join(usageImportBaseDir, "usage-archives")
	}
	usageService := usagesvc.New(st, usagesvc.WithImportSessions(usagesvc.ImportSessionConfig{
		Directory:      filepath.Join(usageImportBaseDir, "usage-imports"),
		ChunkSizeBytes: cfg.UsageImportChunkBytes,
		DiskQuotaBytes: cfg.UsageImportDiskQuotaBytes,
		MaxSessions:    cfg.UsageImportMaxSessions,
		TTL:            cfg.UsageImportSessionTTL,
	}), usagesvc.WithArchive(usagesvc.ArchiveConfig{
		Directory:             usageArchiveDir,
		AggregateReadsEnabled: cfg.DashboardHourlyRollupEnabled,
	}))
	authFileMutationCoordinator := cpaauthfiles.NewMutationCoordinator()
	authFiles := cpaauthfiles.New(nil)
	recoveryAuthFiles := cpaauthfiles.New(nil, tokenrecoverysvc.DefaultCPAAuthFileOperationTimeout)
	tokenRecoveryService := tokenrecoverysvc.NewWithOptions(tokenrecoverysvc.Options{
		Tasks:         st,
		SetupResolver: managerConfigService,
		// Recovery is the only CPAM workflow allowed to wait through a busy
		// CPA Core auth-file write. Keep ordinary panel endpoints on their
		// existing 60-second client budget.
		AuthFiles:           recoveryAuthFiles,
		MutationCoordinator: authFileMutationCoordinator,
		Acquirer: tokenacquisition.New(tokenacquisition.Config{
			BaseURL: cfg.TokenAcquisitionBaseURL,
			APIKey:  cfg.TokenAcquisitionAPIKey,
		}),
		AutomaticEnabled: func(ctx context.Context) bool {
			return accountProcessingPolicyService.RuntimeSettings(ctx).CodexReauthAutoUpdateEnabled
		},
		WorkerCount: tokenrecoverysvc.RecommendedTokenAcquisitionWorkerCount,
	})
	automaticTokenRecoverySignal := tokenrecoverysvc.NewAutomaticSignalGate(tokenrecoverysvc.AutomaticSignalGateOptions{
		Recovery:      tokenRecoveryService,
		SetupResolver: managerConfigService,
		AuthFiles:     authFiles,
		Enabled: func(ctx context.Context) bool {
			return accountProcessingPolicyService.RuntimeSettings(ctx).CodexReauthAutoUpdateEnabled
		},
	})
	credentialRuntimeService := credentialruntimesvc.NewWithOptions(credentialruntimesvc.Options{
		SetupResolver:  managerConfigService,
		AuthFiles:      authFiles,
		RecoveryLookup: tokenRecoveryService,
	})
	proxyService := proxysvc.NewWithMutationCoordinator(
		managerConfigService,
		authFileMutationCoordinator,
		st,
	)
	proxyOverloadService := proxyoverloadsvc.New(proxyoverloadsvc.Options{
		SetupResolver: managerConfigService,
		AuthFiles:     authFiles,
		Evidence:      st,
		ProxySettings: st,
	})
	proxyPoolStateRegistry := proxypoolstatesvc.New(st)
	exitIPChecker := proxyreplacementsvc.NewExitIPChecker(cfg.ProxyExitIPCheckURL)
	codexInspectionService := codexinspectionsvc.NewWithOptions(
		st,
		managerConfigService,
		codexinspectionsvc.ServiceOptions{
			AuthFileMutationCoordinator: authFileMutationCoordinator,
			ReauthRecoveryNotifier:      automaticTokenRecoverySignal,
			ProxyExitIPChecker:          exitIPChecker,
			ProxyPoolState:              proxyPoolStateRegistry,
		},
	)
	proxyReplacementService := proxyreplacementsvc.NewWithOptions(proxyreplacementsvc.Options{
		Tasks:               st.ProxyReplacements,
		Settings:            st,
		PoolState:           proxyPoolStateRegistry,
		SetupResolver:       managerConfigService,
		AuthFiles:           authFiles,
		MutationCoordinator: authFileMutationCoordinator,
		Invalidator:         proxyService,
		InspectionResults:   st.CodexInspections,
		ExitIPChecker:       exitIPChecker,
	})
	credentialListService := credentiallistsvc.NewWithRecentRecoveryAndGlobalMetricsReader(
		proxyService,
		st,
		tokenRecoveryService,
		credentiallistsvc.NewStoreGlobalMetricsReader(st, st),
	)
	proxyService.SetCredentialListInvalidator(credentialListService.Invalidate)
	monitoringService := monitoringsvc.New(st, cfg.DashboardHourlyRollupEnabled)
	return &Context{
		UpdateCheckService:           updatechecksvc.New(st, buildinfo.Version, buildinfo.SourceCommit, os.Getenv("CPAMP_UPDATE_CHECK_ENABLED") != "false"),
		Config:                       cfg,
		Store:                        st,
		Collector:                    collectorManager,
		StartedAt:                    startedAt,
		ServiceID:                    serviceID,
		AdminAuthService:             adminauthsvc.New(cfg, st),
		SetupService:                 setupsvc.New(cfg, st, collectorService, managerConfigService, startedAt, serviceID),
		ManagerConfigService:         managerConfigService,
		CollectorService:             collectorService,
		UsageService:                 usageService,
		DashboardService:             dashboardsvc.New(st, cfg.DashboardHourlyRollupEnabled),
		CodexInspectionService:       codexInspectionService,
		TokenRecoveryService:         tokenRecoveryService,
		TokenRecoveryAutomaticSignal: automaticTokenRecoverySignal,
		CredentialRuntimeService:     credentialRuntimeService,
		CredentialListService:        credentialListService,
		MonitoringService:            monitoringService,
		QuotaSnapshotService:         quotasnapshotsvc.New(st),
		ModelPriceService:            modelpricesvc.NewMultiSourceWithModelsDev(st, modelsDevModelPriceSyncURL, modelPriceSyncURL, openRouterModelPriceSyncURL, managerConfigService),
		APIKeyAliasService:           apikeyaliassvc.New(st),
		AccountActionService: accountactionsvc.NewWithMutationCoordinator(
			st,
			managerConfigService,
			authFileMutationCoordinator,
		),
		AccountProcessingPolicyService: accountProcessingPolicyService,
		AuthFileMutationCoordinator:    authFileMutationCoordinator,
		ProxyService:                   proxyService,
		ProxyOverloadService:           proxyOverloadService,
		ProxyReplacementService:        proxyReplacementService,
		AuthFileBatchUploadService: authfilesbatchsvc.NewWithInventoryInvalidator(
			managerConfigService,
			proxyService,
		),
		AuthFileExportService: authfilesexportsvc.NewWithOptions(authfilesexportsvc.Options{
			SetupResolver: managerConfigService,
			AuthFiles:     authFiles,
		}),
		AccountBannedAuthFileDeleteService: authfilesbanneddeletesvc.NewWithOptions(authfilesbanneddeletesvc.Options{
			SetupResolver:       managerConfigService,
			Recovery:            tokenRecoveryService,
			AuthFiles:           authFiles,
			MutationCoordinator: authFileMutationCoordinator,
			Invalidator:         proxyService,
		}),
		SelectedAuthFileDeleteService: authfilesselecteddeletesvc.NewWithOptions(authfilesselecteddeletesvc.Options{
			SetupResolver:       managerConfigService,
			AuthFiles:           authFiles,
			MutationCoordinator: authFileMutationCoordinator,
			Invalidator:         proxyService,
		}),
		PanelService:             panelsvc.New(cfg.PanelPath, embeddedPanel),
		AutomationRuntimeService: runtimeService,
	}
}
