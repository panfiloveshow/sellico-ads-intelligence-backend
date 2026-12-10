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

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/app"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/config"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/collector"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/llm"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/ozon"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/sellico"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/seo"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/uzum"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/integration/wb"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/service"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/transport"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/transport/handler"
	"github.com/panfiloveshow/sellico-ads-intelligence-backend/internal/worker"
	embeddedopenapi "github.com/panfiloveshow/sellico-ads-intelligence-backend/openapi"
)

const workspaceSyncTimeout = 60 * time.Minute

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := config.Load()
	deps, err := app.NewDependencies(ctx, cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bootstrap api dependencies: %v\n", err)
		os.Exit(1)
	}
	defer deps.Close()

	wbClient := wb.NewClient(cfg, deps.Logger).WithAdGuard(deps.Queries)
	ozonSellerClient := ozon.NewSellerClient(cfg, deps.Logger)
	ozonPerfClient := ozon.NewPerfClient(cfg, deps.Logger).WithAdGuard(deps.Queries)
	uzumClient := uzum.NewClient(cfg.UzumAPIBaseURL)
	asynqRedisOpt, err := asynq.ParseRedisURI(cfg.RedisURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "parse api redis uri: %v\n", err)
		os.Exit(1)
	}
	asynqClient := asynq.NewClient(asynqRedisOpt)
	defer asynqClient.Close()

	// Sellico SSO mode: real users authenticate on sellico.ru and the frontend
	// embeds our raw Bearer token (their personal Sellico token) in every API
	// call. SharedAuth middleware validates that token via GET /api/user, and
	// SharedTenantScope resolves X-Workspace-ID against the user's available
	// Sellico workspaces — both implemented by SellicoBridgeService.
	//
	// The local /api/v1/auth/{register,login,refresh} endpoints are still wired
	// (handler not removed) but now serve no purpose for production users; any
	// request that arrives without a valid Sellico bearer hits 401.
	sellicoClient := sellico.NewClient(cfg.SellicoAPIBaseURL, cfg.SellicoAPITimeout)
	sellicoTokenManager := sellico.NewServiceTokenManager(sellicoClient, sellico.ServiceTokenConfig{
		StaticToken: cfg.SellicoServiceToken,
		Email:       cfg.SellicoServiceEmail,
		Password:    cfg.SellicoServicePassword,
	})
	productsClient := sellico.NewClient(cfg.ProductsAPIBaseURL, cfg.SellicoAPITimeout)
	var unitEconomicsReadinessProvider service.UnitEconomicsReadinessProvider
	if cfg.ProductsAPIBaseURL != "" && cfg.ProductsAPIToken != "" && cfg.ProductsUnitEconomicsReadinessPath != "" && cfg.SellicoUnitEconomicsExportPath != "" {
		unitEconomicsReadinessProvider = service.NewProductsUnitEconomicsReadinessProvider(
			deps.Queries, productsClient, cfg.ProductsAPIToken,
			cfg.ProductsUnitEconomicsReadinessPath, cfg.SellicoUnitEconomicsExportPath, cfg.ProductsUnitEconomicsMaxAge,
		)
	} else if sellicoTokenManager.IsConfigured() && cfg.SellicoUnitEconomicsReadinessPath != "" {
		unitEconomicsReadinessProvider = service.NewSellicoUnitEconomicsReadinessProvider(sellicoClient, sellicoTokenManager, cfg.SellicoUnitEconomicsReadinessPath, deps.Logger)
	}
	unitEconomicsReadinessConfigured := unitEconomicsReadinessProvider != nil
	authService := service.NewAuthService(deps.Queries, cfg.JWTSecret, cfg.JWTAccessTokenTTL, cfg.JWTRefreshTokenTTL)
	workspaceService := service.NewWorkspaceService(deps.Queries)
	sellicoBridgeService := service.NewSellicoBridgeService(deps.Queries, sellicoClient, []byte(cfg.EncryptionKey))
	sellerCabinetService := service.NewSellerCabinetService(deps.Queries, []byte(cfg.EncryptionKey), wbClient, sellicoClient)
	if sellicoTokenManager.IsConfigured() {
		sellerCabinetService = sellerCabinetService.WithServiceAccount(sellicoTokenManager)
	}
	adsReadService := service.NewAdsReadService(deps.Queries, wbClient, []byte(cfg.EncryptionKey), deps.Logger,
		service.WithAdsReadLimits(cfg.AdsReadEntityLimit, cfg.AdsReadStatsLimit),
		service.WithAdsReadBackendVersion(cfg.AppVersion),
		service.WithAdsReadUnitEconomicsConfigured(unitEconomicsReadinessConfigured),
	)
	syncJobService := service.NewSyncJobService(deps.Queries, workspaceSyncEnqueuerFunc(func(workspaceID uuid.UUID, jobRunID *uuid.UUID, metadata map[string]any) (string, error) {
		task, taskErr := worker.NewWorkspaceTaskWithMetadata(worker.TaskSyncWorkspace, workspaceID, jobRunID, metadata)
		if taskErr != nil {
			return "", taskErr
		}
		_, taskErr = asynqClient.Enqueue(task, asynq.Queue(worker.QueueWBSync), asynq.MaxRetry(10), asynq.Timeout(workspaceSyncTimeout), asynq.Unique(55*time.Minute))
		if errors.Is(taskErr, asynq.ErrDuplicateTask) {
			return "already_queued", nil
		}
		if taskErr == nil {
			return "enqueued", nil
		}
		return "", taskErr
	}))
	campaignService := service.NewCampaignService(deps.Queries)
	phraseService := service.NewPhraseService(deps.Queries)
	recommendationEnqueuer := recommendationEnqueuerFunc(func(workspaceID uuid.UUID) (string, error) {
		task, taskErr := worker.NewWorkspaceTask(worker.TaskGenerateRecommendations, workspaceID)
		if taskErr != nil {
			return "", taskErr
		}
		_, taskErr = asynqClient.Enqueue(task, asynq.Queue(worker.QueueRecommendations), asynq.MaxRetry(10), asynq.Timeout(30*time.Minute), asynq.Unique(5*time.Minute))
		if taskErr == nil {
			return "enqueued", nil
		}
		if errors.Is(taskErr, asynq.ErrDuplicateTask) {
			return "already_queued", nil
		}
		return "", taskErr
	})
	bidService := service.NewBidService(deps.Queries, recommendationEnqueuer, deps.Logger)
	productService := service.NewProductService(deps.Queries)
	positionService := service.NewPositionService(deps.Queries, recommendationEnqueuer, deps.Logger)
	serpService := service.NewSERPService(deps.Queries, deps.DB, recommendationEnqueuer, deps.Logger)
	recommendationService := service.NewRecommendationService(deps.Queries)
	notificationService := service.NewNotificationService(deps.Queries, nil, deps.Logger)
	recommendationJobService := service.NewRecommendationJobService(deps.Queries, recommendationEnqueuer)
	exportService := service.NewExportService(deps.Queries, cfg.ExportStoragePath, exportEnqueuerFunc(func(workspaceID, exportID uuid.UUID) error {
		task, taskErr := worker.NewExportTask(workspaceID, exportID)
		if taskErr != nil {
			return taskErr
		}
		_, taskErr = asynqClient.Enqueue(task, asynq.Queue(worker.QueueExports), asynq.MaxRetry(10), asynq.Timeout(30*time.Minute))
		return taskErr
	}))
	countService := service.NewCountService(deps.Queries)
	strategyService := service.NewStrategyService(deps.Queries)
	campaignActionOpts := []service.CampaignActionOption{}
	if unitEconomicsReadinessConfigured {
		campaignActionOpts = append(campaignActionOpts, service.WithCampaignActionUnitEconomicsReadinessProvider(
			unitEconomicsReadinessProvider,
		))
		deps.Logger.Info().Str("path", cfg.ProductsUnitEconomicsReadinessPath).Msg("unit-economics readiness enabled for campaign actions")
	}
	campaignActionService := service.NewCampaignActionService(deps.Queries, wbClient, []byte(cfg.EncryptionKey), deps.Logger, campaignActionOpts...)
	campaignPhraseService := service.NewCampaignPhraseService(deps.Queries)
	semanticsService := service.NewSemanticsService(deps.Queries, deps.Logger)
	competitorService := service.NewCompetitorService(deps.Queries, deps.Logger)
	seoAnalyzerService := service.NewSEOAnalyzerService(deps.Queries, semanticsService, deps.Logger)
	deliveryService := service.NewDeliveryService(deps.Queries, wbClient, deps.Logger)
	productEventService := service.NewProductEventService(deps.Queries, deps.Logger)
	productEconomicsService := service.NewProductEconomicsService(deps.Queries)
	repricerService := service.NewRepricerService(deps.Queries, wbClient, []byte(cfg.EncryptionKey), deps.Logger,
		service.WithRepricerStrategyService(strategyService),
		service.WithRepricerEngine(service.NewPriceEngine(deps.Logger)),
	)
	ozonSyncService := service.NewOzonSyncService(deps.Queries, ozonSellerClient, ozonPerfClient, []byte(cfg.EncryptionKey), deps.Logger)
	ozonCampaignActionsService := service.NewOzonCampaignActionsService(deps.Queries, ozonPerfClient, []byte(cfg.EncryptionKey), deps.Logger)
	ozonRepricerService := service.NewOzonRepricerService(deps.Queries, ozonSellerClient, []byte(cfg.EncryptionKey), deps.Logger)
	uzumPriceExecutor := service.NewUzumPriceExecutor(uzumClient, sellicoClient, sellicoTokenManager, deps.Logger)
	uzumMarketingService := service.NewUzumMarketingService(uzumClient, sellicoClient, sellicoTokenManager, deps.Logger)
	if cfg.ManagerPriceExecutionEnabled {
		validator := service.NewManagerPriceFinancialValidator(cfg.ProductsAPIBaseURL)
		service.WithManagerWBPriceValidator(validator)(repricerService)
		ozonRepricerService.WithManagerPriceValidator(validator)
	}
	// AI manager in the API process serves listings + copilot approvals; the
	// LLM client is only used by the worker, so it may be disabled here.
	ozonAIManager := service.NewOzonAIManagerService(deps.Queries, ozonPerfClient, ozonCampaignActionsService, llm.NewClient(llm.Config{
		BaseURL:        cfg.LLMBaseURL,
		APIKey:         cfg.LLMAPIKey,
		Model:          cfg.LLMModel,
		FallbackModels: cfg.LLMFallbackModels,
		Timeout:        cfg.LLMTimeout,
		MaxTokens:      cfg.LLMMaxTokens,
	}, deps.Logger), []byte(cfg.EncryptionKey), deps.Logger).
		WithContentModel(cfg.LLMContentModel).
		WithSEOFunnel(seo.NewClient(cfg.SEOAPIBaseURL, cfg.SEOAPIToken, 0)).
		WithReviews(collector.NewClient(cfg.CollectorAPIBaseURL, cfg.CollectorAPIToken, 0))
	eventBroker := service.NewEventBroker()
	workspaceSettingsService := service.NewWorkspaceSettingsService(deps.Queries)
	extensionService := service.NewExtensionService(deps.Queries, cfg.AppVersion)
	auditLogService := service.NewAuditLogService(deps.Queries)
	jobRunService := service.NewJobRunService(deps.Queries, jobRunRetryEnqueuerFunc{
		enqueueWorkspaceTaskFn: func(taskType string, workspaceID uuid.UUID) (string, error) {
			task, taskErr := worker.NewWorkspaceTask(taskType, workspaceID)
			if taskErr != nil {
				return "", taskErr
			}

			queue := worker.QueueWBSync
			timeout := 30 * time.Minute
			if taskType == worker.TaskSyncWorkspace {
				timeout = workspaceSyncTimeout
			}
			opts := []asynq.Option{asynq.MaxRetry(10), asynq.Timeout(timeout)}
			switch taskType {
			case worker.TaskSyncWorkspace:
				queue = worker.QueueWBSync
				opts = append(opts, asynq.Unique(5*time.Minute))
			case worker.TaskSyncCampaigns:
				queue = worker.QueueWBCampaigns
			case worker.TaskSyncCampaignStats:
				queue = worker.QueueWBCampaignStats
			case worker.TaskSyncPhrases:
				queue = worker.QueueWBPhrases
			case worker.TaskSyncProducts:
				queue = worker.QueueWBProducts
			case worker.TaskGenerateRecommendations:
				queue = worker.QueueRecommendations
				opts = append(opts, asynq.Unique(5*time.Minute))
			default:
				return "", fmt.Errorf("unsupported retry task type: %s", taskType)
			}

			opts = append([]asynq.Option{asynq.Queue(queue)}, opts...)
			_, taskErr = asynqClient.Enqueue(task, opts...)
			if taskErr == nil {
				return "enqueued", nil
			}
			if errors.Is(taskErr, asynq.ErrDuplicateTask) {
				return "already_queued", nil
			}
			return "", taskErr
		},
		enqueueExportTaskFn: func(workspaceID, exportID uuid.UUID) (string, error) {
			task, taskErr := worker.NewExportTask(workspaceID, exportID)
			if taskErr != nil {
				return "", taskErr
			}
			_, taskErr = asynqClient.Enqueue(task, asynq.Queue(worker.QueueExports), asynq.MaxRetry(10), asynq.Timeout(30*time.Minute))
			if taskErr != nil {
				return "", taskErr
			}
			return "enqueued", nil
		},
	})

	// CRM RBAC: чекер прав подключается только при настроенном сервисном
	// аккаунте — иначе middleware работает по легаси-ролям (bootable без CRM).
	var crmPermissionChecker transport.PermissionChecker
	if sellicoTokenManager.IsConfigured() {
		crmPermissionChecker = sellico.NewPermissionChecker(sellicoClient, sellicoTokenManager, 0)
	}

	router := transport.NewRouter(transport.RouterDeps{
		CORSAllowOrigins:                    cfg.CORSAllowOrigins,
		PermissionChecker:                   crmPermissionChecker,
		ManagerAccessVerifier:               sellicoClient,
		ManagerAdsHandler:                   handler.NewManagerAdsHandler(service.NewManagerAdsService(deps.Queries, sellicoClient)),
		ManagerAdAdvancedHandler:            handler.NewManagerAdAdvancedHandler(service.NewManagerAdAdvancedService(deps.Queries, sellicoClient, cfg.ManagerAdExecutionEnabled)),
		ManagerAdContextHandler:             handler.NewManagerAdContextHandler(service.NewManagerAdContextService(deps.Queries, sellicoClient, wbClient, ozonPerfClient, []byte(cfg.EncryptionKey))),
		ManagerAdExecutionControlHandler:    handler.NewManagerAdExecutionControlHandler(service.NewManagerAdExecutionControlService(deps.Queries, sellicoClient, service.NewManagerAdContextService(deps.Queries, sellicoClient, wbClient, ozonPerfClient, []byte(cfg.EncryptionKey)), cfg.ManagerAdAccountControlEnabled)),
		ManagerAdOperationsHandler:          handler.NewManagerAdOperationsHandler(service.NewManagerAdOperationsService(deps.Queries, sellicoClient, service.NewManagerAdContextService(deps.Queries, sellicoClient, wbClient, ozonPerfClient, []byte(cfg.EncryptionKey)), cfg.ManagerAdExecutionEnabled)),
		ManagerPriceExecutionControlHandler: handler.NewManagerPriceExecutionControlHandler(service.NewManagerPriceExecutionControlService(deps.Queries, sellicoClient, wbClient, ozonSellerClient, []byte(cfg.EncryptionKey), cfg.ManagerPriceAccountControlEnabled)),
		ManagerLegacyPriceReviewHandler:     handler.NewManagerLegacyPriceReviewHandler(service.NewManagerLegacyPriceReviewService(deps.Queries, sellicoClient, wbClient, ozonSellerClient, []byte(cfg.EncryptionKey), cfg.ManagerLegacyPriceReviewEnabled)),
		ManagerPriceHandler:                 handler.NewManagerPriceHandler(service.NewManagerPriceExecutor(deps.Queries, sellicoClient, repricerService, ozonRepricerService, cfg.ManagerPriceExecutionEnabled)),
		LegacyPriceDispatchHandler:          handler.NewLegacyPriceDispatchHandler(service.NewLegacyPriceDispatchService(deps.Queries, cfg.LegacyPriceDispatchEnabled), cfg.PriceDispatchGateSecret),
		RateLimit: transport.RateLimitOpts{
			RequestsPerSecond: cfg.RateLimitRPS,
			Burst:             cfg.RateLimitBurst,
		},
		JWTSecret:         cfg.JWTSecret,
		MembershipChecker: workspaceService,
		// Sellico SSO: bearer token is the user's Sellico personal token.
		// `Authenticate` calls GET sellico.ru/api/user to validate + load profile.
		// `ResolveWorkspaceAccess` calls GET sellico.ru/api/workspaces and matches
		// X-Workspace-ID against the user's available workspaces, syncing the
		// matched workspace into our local DB on first hit (so seller_cabinets
		// and friends can foreign-key against a real local UUID).
		Authenticator:            sellicoBridgeService,
		WorkspaceResolver:        sellicoBridgeService,
		DocsHandler:              handler.NewDocsHandler(embeddedopenapi.Spec),
		HealthHandler:            handler.NewHealthHandler(deps.Ready),
		AuthHandler:              handler.NewAuthHandler(authService),
		WorkspaceHandler:         handler.NewWorkspaceHandler(workspaceService),
		SellerCabinetHandler:     handler.NewSellerCabinetHandler(sellerCabinetSyncFacade{sellerCabinetService, syncJobService}),
		AdsReadHandler:           handler.NewAdsReadHandler(adsReadService).WithClientReports(notificationService, recommendationService),
		CampaignHandler:          handler.NewCampaignHandler(campaignService).WithCounter(countService),
		PhraseHandler:            handler.NewPhraseHandler(phraseService),
		BidHandler:               handler.NewBidHandler(bidService),
		ProductHandler:           handler.NewProductHandler(productService).WithCounter(countService),
		PositionHandler:          handler.NewPositionHandler(positionService),
		SERPHandler:              handler.NewSERPHandler(serpService),
		RecommendationHandler:    handler.NewRecommendationHandler(recommendationTriggerFacade{recommendationService, recommendationJobService}).WithCounter(countService),
		ExportHandler:            handler.NewExportHandler(exportService).WithCounter(countService),
		ExtensionHandler:         handler.NewExtensionHandler(extensionService, cfg.JWTSecret),
		AuditLogHandler:          handler.NewAuditLogHandler(auditLogService),
		JobRunHandler:            handler.NewJobRunHandler(jobRunService),
		EventsHandler:            handler.NewEventsHandler(eventBroker),
		WorkspaceSettingsHandler: handler.NewWorkspaceSettingsHandler(workspaceSettingsService),
		StrategyHandler: handler.NewStrategyHandler(strategyService).WithRunTrigger(func(_ context.Context, workspaceID uuid.UUID) error {
			task, taskErr := worker.NewWorkspaceTask(worker.TaskBidAutomation, workspaceID)
			if taskErr != nil {
				return taskErr
			}
			_, taskErr = asynqClient.Enqueue(task, asynq.Queue(worker.QueueBidAutomation), asynq.MaxRetry(10), asynq.Timeout(15*time.Minute), asynq.Unique(10*time.Minute))
			if errors.Is(taskErr, asynq.ErrDuplicateTask) {
				return nil
			}
			return taskErr
		}),
		CampaignActionHandler:   handler.NewCampaignActionHandler(campaignActionService, campaignPhraseService),
		SemanticsHandler:        handler.NewSemanticsHandler(semanticsService),
		CompetitorHandler:       handler.NewCompetitorHandler(competitorService),
		DeliveryHandler:         handler.NewDeliveryHandler(deliveryService),
		SEOHandler:              handler.NewSEOHandler(seoAnalyzerService),
		ProductEventHandler:     handler.NewProductEventHandler(productEventService),
		ProductEconomicsHandler: handler.NewProductEconomicsHandler(productEconomicsService),
		PriceHandler: handler.NewPriceHandler(repricerService,
			func(workspaceID uuid.UUID) error {
				task, taskErr := worker.NewWorkspaceTask(worker.TaskRepricer, workspaceID)
				if taskErr != nil {
					return taskErr
				}
				_, taskErr = asynqClient.Enqueue(task, asynq.Queue(worker.QueueRepricer), asynq.MaxRetry(5), asynq.Timeout(30*time.Minute), asynq.Unique(5*time.Minute))
				if errors.Is(taskErr, asynq.ErrDuplicateTask) {
					return nil // already queued — treat repeated clicks as success
				}
				return taskErr
			},
			func(workspaceID uuid.UUID) error {
				task, taskErr := worker.NewWorkspaceTask(worker.TaskSyncPrices, workspaceID)
				if taskErr != nil {
					return taskErr
				}
				_, taskErr = asynqClient.Enqueue(task, asynq.Queue(worker.QueueRepricer), asynq.MaxRetry(3), asynq.Timeout(15*time.Minute), asynq.Unique(2*time.Minute))
				if errors.Is(taskErr, asynq.ErrDuplicateTask) {
					return nil // already queued — treat repeated clicks as success
				}
				return taskErr
			}),
		OzonHandler: handler.NewOzonHandler(ozonSyncService, ozonCampaignActionsService, func(cabinetID uuid.UUID) error {
			task, taskErr := worker.NewOzonCabinetTask(cabinetID)
			if taskErr != nil {
				return taskErr
			}
			_, taskErr = asynqClient.Enqueue(task, asynq.Queue(worker.QueueOzonSync), asynq.MaxRetry(3), asynq.Timeout(30*time.Minute), asynq.Unique(5*time.Minute))
			if errors.Is(taskErr, asynq.ErrDuplicateTask) {
				return nil // already queued — treat repeated clicks as success
			}
			return taskErr
		}).WithAI(ozonAIManager, func(cabinetID uuid.UUID) error {
			task, taskErr := worker.NewOzonAIRunTask(cabinetID, "manual")
			if taskErr != nil {
				return taskErr
			}
			_, taskErr = asynqClient.Enqueue(task, asynq.Queue(worker.QueueOzonSync), asynq.MaxRetry(1), asynq.Timeout(45*time.Minute), asynq.Unique(5*time.Minute))
			if errors.Is(taskErr, asynq.ErrDuplicateTask) {
				return nil // already queued — treat repeated clicks as success
			}
			return taskErr
		}).WithRepricer(ozonRepricerService, func(workspaceID uuid.UUID) error {
			task, taskErr := worker.NewWorkspaceTask(worker.TaskOzonRepricerRun, workspaceID)
			if taskErr != nil {
				return taskErr
			}
			_, taskErr = asynqClient.Enqueue(task, asynq.Queue(worker.QueueOzonSync), asynq.MaxRetry(2), asynq.Timeout(30*time.Minute), asynq.Unique(5*time.Minute))
			if errors.Is(taskErr, asynq.ErrDuplicateTask) {
				return nil // already queued — treat repeated clicks as success
			}
			return taskErr
		}),
		UzumPriceHandler: handler.NewUzumPriceHandler(uzumPriceExecutor).WithMarketingService(uzumMarketingService),
	})

	addr := fmt.Sprintf("%s:%d", cfg.ServerHost, cfg.ServerPort)
	server := &http.Server{
		Addr:              addr,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		deps.Logger.Info().Str("addr", addr).Msg("starting api server")
		errCh <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			deps.Logger.Error().Err(err).Msg("api shutdown failed")
			os.Exit(1)
		}
	case err := <-errCh:
		if err != nil && err != http.ErrServerClosed {
			deps.Logger.Error().Err(err).Msg("api server stopped unexpectedly")
			os.Exit(1)
		}
	}
}

type exportEnqueuerFunc func(workspaceID, exportID uuid.UUID) error

func (f exportEnqueuerFunc) EnqueueExport(workspaceID, exportID uuid.UUID) error {
	return f(workspaceID, exportID)
}

type workspaceSyncEnqueuerFunc func(workspaceID uuid.UUID, jobRunID *uuid.UUID, metadata map[string]any) (string, error)

func (f workspaceSyncEnqueuerFunc) EnqueueWorkspaceSync(workspaceID uuid.UUID, jobRunID *uuid.UUID, metadata map[string]any) (string, error) {
	return f(workspaceID, jobRunID, metadata)
}

type sellerCabinetSyncFacade struct {
	*service.SellerCabinetService
	*service.SyncJobService
}

func (f sellerCabinetSyncFacade) TriggerSellerCabinetSync(ctx context.Context, actorID uuid.UUID, token, workspaceRef string, workspaceID uuid.UUID, cabinetRef string) (*service.SyncTriggerResult, error) {
	cabinetID, err := f.SellerCabinetService.ResolveCabinetID(ctx, token, workspaceRef, workspaceID, cabinetRef)
	if err != nil {
		return nil, err
	}

	return f.SyncJobService.TriggerSellerCabinetSync(ctx, actorID, workspaceID, cabinetID)
}

type recommendationEnqueuerFunc func(workspaceID uuid.UUID) (string, error)

func (f recommendationEnqueuerFunc) EnqueueRecommendationGeneration(workspaceID uuid.UUID) (string, error) {
	return f(workspaceID)
}

type recommendationTriggerFacade struct {
	*service.RecommendationService
	*service.RecommendationJobService
}

type jobRunRetryEnqueuerFunc struct {
	enqueueWorkspaceTaskFn func(taskType string, workspaceID uuid.UUID) (string, error)
	enqueueExportTaskFn    func(workspaceID, exportID uuid.UUID) (string, error)
}

func (f jobRunRetryEnqueuerFunc) EnqueueWorkspaceTask(taskType string, workspaceID uuid.UUID) (string, error) {
	return f.enqueueWorkspaceTaskFn(taskType, workspaceID)
}

func (f jobRunRetryEnqueuerFunc) EnqueueExportTask(workspaceID, exportID uuid.UUID) (string, error) {
	return f.enqueueExportTaskFn(workspaceID, exportID)
}
