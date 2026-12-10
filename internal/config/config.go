package config

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all application configuration loaded from environment variables.
type Config struct {
	// Server
	ServerHost string // env: SERVER_HOST, default: "0.0.0.0"
	ServerPort int    // env: SERVER_PORT, default: 8080
	AppVersion string // env: APP_VERSION, default: "dev"

	// Database
	DatabaseURL       string        // env: DATABASE_URL, required
	DBMaxConns        int           // env: DB_MAX_CONNS, default: 25
	DBMinConns        int           // env: DB_MIN_CONNS, default: 5
	DBMaxConnIdleTime time.Duration // env: DB_MAX_CONN_IDLE_TIME, default: 5m

	// Redis
	RedisURL string // env: REDIS_URL, required

	// JWT
	JWTSecret          string        // env: JWT_SECRET, required
	JWTAccessTokenTTL  time.Duration // env: JWT_ACCESS_TOKEN_TTL, default: 15m
	JWTRefreshTokenTTL time.Duration // env: JWT_REFRESH_TOKEN_TTL, default: 168h

	// Encryption
	EncryptionKey string // env: ENCRYPTION_KEY, required

	// WB API
	WBAPIBaseURL   string // env: WB_API_BASE_URL, default: "https://advert-api.wildberries.ru"
	WBAPIRateLimit int    // env: WB_API_RATE_LIMIT, default: 10
	// Зарегистрированный в партнёрской программе WB User-Agent сервиса —
	// ставится на все исходящие запросы к WB.
	WBServiceUserAgent string // env: WB_SERVICE_USER_AGENT

	// Ads Read service per-query data caps. Previously hardcoded as constants in
	// internal/service/ads_read_loader.go and tuned during the OOM incident; lifted
	// to config so ops can adjust per-deployment without a code change. A future
	// per-workspace override is tracked in the v1.0 roadmap.
	AdsReadEntityLimit int // env: ADS_READ_ENTITY_LIMIT, default: 5000
	AdsReadStatsLimit  int // env: ADS_READ_STATS_LIMIT, default: 20000

	// Ozon APIs (phase 1: read-only sync)
	OzonSellerAPIBaseURL string // env: OZON_SELLER_API_BASE_URL, default: "https://api-seller.ozon.ru"
	OzonPerfAPIBaseURL   string // env: OZON_PERF_API_BASE_URL, default: "https://api-performance.ozon.ru"

	// Uzum Seller OpenAPI (Contour A direct price executor)
	UzumAPIBaseURL string // env: UZUM_API_BASE_URL, default: "https://api-seller.uzum.uz/api/seller-openapi"

	// LLM (Ozon AI autopilot; provider-agnostic OpenAI-compatible endpoint).
	// Empty LLM_API_KEY disables the AI module entirely (no scheduling, runs
	// recorded as 'skipped'). The default free-tier provider has multi-minute
	// latency per request — hence the 10m default timeout.
	LLMBaseURL string // env: LLM_BASE_URL, default: "https://openrouter.ai/api/v1"
	LLMAPIKey  string // env: LLM_API_KEY, empty = AI disabled
	LLMModel   string // env: LLM_MODEL, default: "z-ai/glm-5.2:free"
	// LLMFallbackModels — модели, на которые переходим, когда основная отвечает
	// 404/402 или исчерпала ретраи на 429/5xx. env: LLM_FALLBACK_MODELS, через
	// запятую.
	LLMFallbackModels []string
	// LLMContentModel — модель для текстового контента (недельные отчёты):
	// задача проще, подходит лёгкая бесплатная модель. Пустая = основная.
	// env: LLM_CONTENT_MODEL
	LLMContentModel string
	LLMTimeout      time.Duration // env: LLM_TIMEOUT, default: 10m
	LLMMaxTokens    int           // env: LLM_MAX_TOKENS, default: 8192

	// WB Catalog Parser
	WBParserMinDelay time.Duration // env: WB_PARSER_MIN_DELAY, default: 2s
	WBParserProxies  []string      // env: WB_PARSER_PROXIES, comma-separated

	// Export
	ExportStoragePath string // env: EXPORT_STORAGE_PATH, default: "./exports"

	// Email reports
	SMTPHost      string        // env: SMTP_HOST, optional; empty disables email delivery
	SMTPPort      int           // env: SMTP_PORT, default: 587
	SMTPUsername  string        // env: SMTP_USERNAME, optional
	SMTPPassword  string        // env: SMTP_PASSWORD, optional
	SMTPFromEmail string        // env: SMTP_FROM_EMAIL, required when SMTP_HOST is set
	SMTPFromName  string        // env: SMTP_FROM_NAME, default: "Sellico Ads Intelligence"
	SMTPTimeout   time.Duration // env: SMTP_TIMEOUT, default: 10s

	// Sellico API
	SellicoAPIBaseURL                 string        // env: SELLICO_API_BASE_URL, default: "https://sellico.ru/api"
	SellicoAPITimeout                 time.Duration // env: SELLICO_API_TIMEOUT, default: 5s
	SellicoUnitEconomicsReadinessPath string        // env: SELLICO_UNIT_ECONOMICS_READINESS_PATH, optional; empty disables bid scale-up economics checks
	SellicoUnitEconomicsExportPath    string        // env: SELLICO_UNIT_ECONOMICS_EXPORT_PATH, cost/commission/tax by nmID; empty disables the repricer economics bridge

	// Products-backend (cost bridge) — separate host from the CRM (sellico.ru/api).
	ProductsAPIBaseURL                 string        // env: PRODUCTS_API_BASE_URL, default "https://products.sellico.ru/api"
	ProductsAPIToken                   string        // env: PRODUCTS_API_TOKEN, shared secret for economics endpoints
	ProductsUnitEconomicsReadinessPath string        // env: PRODUCTS_UNIT_ECONOMICS_READINESS_PATH
	ProductsUnitEconomicsMaxAge        time.Duration // env: PRODUCTS_UNIT_ECONOMICS_MAX_AGE, default 72h
	ManagerPriceAccountControlEnabled  bool          // env: MANAGER_PRICE_ACCOUNT_CONTROL_ENABLED; default off
	PriceDispatchGateSecret            string        // env: PRICE_DISPATCH_GATE_SECRET; separate Products service credential
	ManagerAdAccountControlEnabled     bool          // env: MANAGER_AD_ACCOUNT_CONTROL_ENABLED; default off
	ManagerAdExecutionEnabled          bool          // env: MANAGER_AD_EXECUTION_ENABLED; default off
	ManagerPriceExecutionEnabled       bool          // env: MANAGER_PRICE_EXECUTION_ENABLED; default off
	ManagerLegacyPriceReviewEnabled    bool          // env: MANAGER_LEGACY_PRICE_REVIEW_ENABLED; default off
	LegacyPriceDispatchEnabled         bool          // env: LEGACY_PRICE_DISPATCH_ENABLED; default off (Products price senders retired)

	// Sellico service-account credentials. The backend uses them to call the
	// service-account endpoints documented in financial-dashboard/rules.md
	// (GET /get-integrations, GET /check-permission, etc.). One of these two
	// auth paths must be supplied; both empty disables Sellico-mediated flows.
	//
	//   SELLICO_API_TOKEN — preferred, static bearer; cached forever
	//   SELLICO_EMAIL + SELLICO_PASSWORD — fallback; backend logs in via
	//                                       /api/login at first use, refreshes
	//                                       transparently on 401
	SellicoServiceToken    string // env: SELLICO_API_TOKEN, optional
	SellicoServiceEmail    string // env: SELLICO_EMAIL, optional
	SellicoServicePassword string // env: SELLICO_PASSWORD, optional

	// SEO-service internal exports (card funnel for the AI context).
	// Empty SEO_API_TOKEN disables the bridge entirely.
	SEOAPIBaseURL string // env: SEO_API_BASE_URL, default: "https://seo.sellico.ru/api"
	SEOAPIToken   string // env: SEO_API_TOKEN (= ACCOUNT_SYNC_TOKEN СЕО-сервиса)

	// Collector internal exports (review aggregates for the AI context).
	CollectorAPIBaseURL string // env: COLLECTOR_API_BASE_URL, default: "https://sellico.ru/collector-api"
	CollectorAPIToken   string // env: COLLECTOR_API_TOKEN (= COLLECTOR_SERVICE_TOKEN коллектора)

	// CORS
	CORSAllowOrigins []string // env: CORS_ALLOW_ORIGINS, comma-separated

	// Rate Limiting
	RateLimitRPS   float64 // env: RATE_LIMIT_RPS, default: 20
	RateLimitBurst int     // env: RATE_LIMIT_BURST, default: 40

	// Worker Schedules
	SyncInterval             string // env: SYNC_INTERVAL, default: "@every 1h"
	RecommendationInterval   string // env: RECOMMENDATION_INTERVAL, default: "@every 2h"
	BidAutomationInterval    string // env: BID_AUTOMATION_INTERVAL, default: "@every 15m"
	RepricerInterval         string // env: REPRICER_INTERVAL, default: "@every 1h"
	RepricerPollInterval     string // env: REPRICER_POLL_INTERVAL, default: "@every 5m"
	RepricerScheduleInterval string // env: REPRICER_SCHEDULE_INTERVAL, default: "@every 15m"
	OzonSyncInterval         string // env: OZON_SYNC_INTERVAL, default: "@every 1h"
	OzonStrategyInterval     string // env: OZON_STRATEGY_INTERVAL, default: "@every 1h"
	OzonAIInterval           string // env: OZON_AI_INTERVAL, default: "@every 4h"
	OzonRepricerInterval     string // env: OZON_REPRICER_INTERVAL, default: "@every 1h"
	OzonAnalyticsInterval    string // env: OZON_ANALYTICS_INTERVAL, default: "@every 12h" (analytics/data is 1 req/min per cabinet)
	OzonPostingsInterval     string // env: OZON_POSTINGS_INTERVAL, default: "@every 6h" (FBO/FBS postings → 7×24 orders heatmap)
	OzonAIImpactInterval     string // env: OZON_AI_IMPACT_INTERVAL, default: "@every 12h" (before/after evaluation of applied AI decisions)
	OzonAIWeeklyInterval     string // env: OZON_AI_WEEKLY_INTERVAL, default: "@weekly" (plain-Russian weekly recap per cabinet)
	OzonPhrasesInterval      string // env: OZON_PHRASES_INTERVAL, default: "@every 12h" (async phrases report — 1 generation per account at a time)
	OzonCPOOrdersInterval    string // env: OZON_CPO_ORDERS_INTERVAL, default: "@every 6h" (async CPO promoted-orders report — same 1-generation budget)

	// Logging
	LogLevel string // env: LOG_LEVEL, default: "info"
}

// Load reads configuration from environment variables, validates required fields,
// and terminates the process with a descriptive message if any required variable is missing.
func Load() *Config {
	cfg := &Config{
		ServerHost:                         getEnvOrDefault("SERVER_HOST", "0.0.0.0"),
		ServerPort:                         getEnvAsInt("SERVER_PORT", 8080),
		AppVersion:                         getEnvOrDefault("APP_VERSION", "dev"),
		DatabaseURL:                        requireEnv("DATABASE_URL"),
		DBMaxConns:                         getEnvAsInt("DB_MAX_CONNS", 25),
		DBMinConns:                         getEnvAsInt("DB_MIN_CONNS", 5),
		DBMaxConnIdleTime:                  getEnvAsDuration("DB_MAX_CONN_IDLE_TIME", 5*time.Minute),
		RedisURL:                           requireEnv("REDIS_URL"),
		JWTSecret:                          requireEnv("JWT_SECRET"),
		JWTAccessTokenTTL:                  getEnvAsDuration("JWT_ACCESS_TOKEN_TTL", 15*time.Minute),
		JWTRefreshTokenTTL:                 getEnvAsDuration("JWT_REFRESH_TOKEN_TTL", 168*time.Hour),
		EncryptionKey:                      requireEnv("ENCRYPTION_KEY"),
		WBAPIBaseURL:                       getEnvOrDefault("WB_API_BASE_URL", "https://advert-api.wildberries.ru"),
		WBAPIRateLimit:                     getEnvAsInt("WB_API_RATE_LIMIT", 10),
		WBServiceUserAgent:                 getEnvOrDefault("WB_SERVICE_USER_AGENT", "wbas_sellico.ru2823"),
		AdsReadEntityLimit:                 getEnvAsInt("ADS_READ_ENTITY_LIMIT", 5000),
		AdsReadStatsLimit:                  getEnvAsInt("ADS_READ_STATS_LIMIT", 20000),
		OzonSellerAPIBaseURL:               getEnvOrDefault("OZON_SELLER_API_BASE_URL", "https://api-seller.ozon.ru"),
		OzonPerfAPIBaseURL:                 getEnvOrDefault("OZON_PERF_API_BASE_URL", "https://api-performance.ozon.ru"),
		UzumAPIBaseURL:                     getEnvOrDefault("UZUM_API_BASE_URL", "https://api-seller.uzum.uz/api/seller-openapi"),
		LLMBaseURL:                         getEnvOrDefault("LLM_BASE_URL", "https://openrouter.ai/api/v1"),
		LLMAPIKey:                          getEnvOrDefault("LLM_API_KEY", ""),
		LLMModel:                           getEnvOrDefault("LLM_MODEL", "z-ai/glm-5.2:free"),
		LLMFallbackModels:                  splitAndTrim(getEnvOrDefault("LLM_FALLBACK_MODELS", "nvidia/nemotron-3-super-120b-a12b:free")),
		LLMContentModel:                    getEnvOrDefault("LLM_CONTENT_MODEL", "google/gemma-4-31b-it:free"),
		LLMTimeout:                         getEnvAsDuration("LLM_TIMEOUT", 10*time.Minute),
		LLMMaxTokens:                       getEnvAsInt("LLM_MAX_TOKENS", 8192),
		WBParserMinDelay:                   getEnvAsDuration("WB_PARSER_MIN_DELAY", 2*time.Second),
		WBParserProxies:                    getEnvAsSlice("WB_PARSER_PROXIES", ","),
		ExportStoragePath:                  getEnvOrDefault("EXPORT_STORAGE_PATH", "./exports"),
		SMTPHost:                           getEnvOrDefault("SMTP_HOST", ""),
		SMTPPort:                           getEnvAsInt("SMTP_PORT", 587),
		SMTPUsername:                       getEnvOrDefault("SMTP_USERNAME", ""),
		SMTPPassword:                       getEnvOrDefault("SMTP_PASSWORD", ""),
		SMTPFromEmail:                      getEnvOrDefault("SMTP_FROM_EMAIL", ""),
		SMTPFromName:                       getEnvOrDefault("SMTP_FROM_NAME", "Sellico Ads Intelligence"),
		SMTPTimeout:                        getEnvAsDuration("SMTP_TIMEOUT", 10*time.Second),
		SellicoAPIBaseURL:                  getEnvOrDefault("SELLICO_API_BASE_URL", "https://sellico.ru/api"),
		SellicoAPITimeout:                  getEnvAsDuration("SELLICO_API_TIMEOUT", 5*time.Second),
		SellicoUnitEconomicsReadinessPath:  getEnvOrDefault("SELLICO_UNIT_ECONOMICS_READINESS_PATH", ""),
		SellicoUnitEconomicsExportPath:     getEnvOrDefault("SELLICO_UNIT_ECONOMICS_EXPORT_PATH", "/products/unit-economics/export"),
		ProductsAPIBaseURL:                 getEnvOrDefault("PRODUCTS_API_BASE_URL", "https://products.sellico.ru/api"),
		ProductsAPIToken:                   getEnvOrDefault("PRODUCTS_API_TOKEN", ""),
		ProductsUnitEconomicsReadinessPath: getEnvOrDefault("PRODUCTS_UNIT_ECONOMICS_READINESS_PATH", "/products/unit-economics/readiness"),
		ProductsUnitEconomicsMaxAge:        getEnvAsDuration("PRODUCTS_UNIT_ECONOMICS_MAX_AGE", 72*time.Hour),
		ManagerPriceAccountControlEnabled:  getEnvOrDefault("MANAGER_PRICE_ACCOUNT_CONTROL_ENABLED", "false") == "true",
		PriceDispatchGateSecret:            getEnvOrDefault("PRICE_DISPATCH_GATE_SECRET", ""),
		ManagerAdAccountControlEnabled:     getEnvOrDefault("MANAGER_AD_ACCOUNT_CONTROL_ENABLED", "false") == "true",
		ManagerAdExecutionEnabled:          getEnvOrDefault("MANAGER_AD_EXECUTION_ENABLED", "false") == "true",
		ManagerPriceExecutionEnabled:       getEnvOrDefault("MANAGER_PRICE_EXECUTION_ENABLED", "false") == "true",
		ManagerLegacyPriceReviewEnabled:    getEnvOrDefault("MANAGER_LEGACY_PRICE_REVIEW_ENABLED", "false") == "true",
		LegacyPriceDispatchEnabled:         getEnvOrDefault("LEGACY_PRICE_DISPATCH_ENABLED", "false") == "true",
		SellicoServiceToken:                getEnvOrDefault("SELLICO_API_TOKEN", ""),
		SellicoServiceEmail:                getEnvOrDefault("SELLICO_EMAIL", ""),
		SellicoServicePassword:             getEnvOrDefault("SELLICO_PASSWORD", ""),
		SEOAPIBaseURL:                      getEnvOrDefault("SEO_API_BASE_URL", "https://seo.sellico.ru/api"),
		SEOAPIToken:                        getEnvOrDefault("SEO_API_TOKEN", ""),
		CollectorAPIBaseURL:                getEnvOrDefault("COLLECTOR_API_BASE_URL", "https://sellico.ru/collector-api"),
		CollectorAPIToken:                  getEnvOrDefault("COLLECTOR_API_TOKEN", ""),
		SyncInterval:                       getEnvOrDefault("SYNC_INTERVAL", "@every 1h"),
		RecommendationInterval:             getEnvOrDefault("RECOMMENDATION_INTERVAL", "@every 2h"),
		BidAutomationInterval:              getEnvOrDefault("BID_AUTOMATION_INTERVAL", "@every 15m"),
		RepricerInterval:                   getEnvOrDefault("REPRICER_INTERVAL", "@every 1h"),
		RepricerPollInterval:               getEnvOrDefault("REPRICER_POLL_INTERVAL", "@every 5m"),
		RepricerScheduleInterval:           getEnvOrDefault("REPRICER_SCHEDULE_INTERVAL", "@every 15m"),
		OzonSyncInterval:                   getEnvOrDefault("OZON_SYNC_INTERVAL", "@every 1h"),
		OzonStrategyInterval:               getEnvOrDefault("OZON_STRATEGY_INTERVAL", "@every 1h"),
		OzonAIInterval:                     getEnvOrDefault("OZON_AI_INTERVAL", "@every 4h"),
		OzonRepricerInterval:               getEnvOrDefault("OZON_REPRICER_INTERVAL", "@every 1h"),
		OzonAnalyticsInterval:              getEnvOrDefault("OZON_ANALYTICS_INTERVAL", "@every 12h"),
		OzonPostingsInterval:               getEnvOrDefault("OZON_POSTINGS_INTERVAL", "@every 6h"),
		OzonAIImpactInterval:               getEnvOrDefault("OZON_AI_IMPACT_INTERVAL", "@every 12h"),
		OzonAIWeeklyInterval:               getEnvOrDefault("OZON_AI_WEEKLY_INTERVAL", "@weekly"),
		OzonPhrasesInterval:                getEnvOrDefault("OZON_PHRASES_INTERVAL", "@every 12h"),
		OzonCPOOrdersInterval:              getEnvOrDefault("OZON_CPO_ORDERS_INTERVAL", "@every 6h"),
		CORSAllowOrigins:                   getEnvAsSlice("CORS_ALLOW_ORIGINS", ","),
		RateLimitRPS:                       getEnvAsFloat("RATE_LIMIT_RPS", 20),
		RateLimitBurst:                     getEnvAsInt("RATE_LIMIT_BURST", 40),
		LogLevel:                           getEnvOrDefault("LOG_LEVEL", "info"),
	}

	if err := validateConfig(cfg); err != nil {
		log.Fatal(err)
	}

	return cfg
}

func validateConfig(cfg *Config) error {
	if len(cfg.JWTSecret) < 32 {
		return fmt.Errorf("JWT_SECRET must be at least 32 characters")
	}
	if len([]byte(cfg.EncryptionKey)) != 32 {
		return fmt.Errorf("ENCRYPTION_KEY must be exactly 32 bytes for AES-256")
	}
	if cfg.RateLimitRPS < 0 {
		return fmt.Errorf("RATE_LIMIT_RPS must be non-negative")
	}
	if cfg.RateLimitBurst < 0 {
		return fmt.Errorf("RATE_LIMIT_BURST must be non-negative")
	}
	if cfg.SMTPHost != "" {
		if cfg.SMTPPort <= 0 {
			return fmt.Errorf("SMTP_PORT must be positive when SMTP_HOST is set")
		}
		if cfg.SMTPFromEmail == "" {
			return fmt.Errorf("SMTP_FROM_EMAIL must be set when SMTP_HOST is set")
		}
	}
	return nil
}

// requireEnv returns the value of the environment variable or terminates the process
// with a descriptive error message if the variable is missing or empty.
func requireEnv(key string) string {
	val, ok := os.LookupEnv(key)
	if !ok || val == "" {
		log.Fatalf("required environment variable %s is not set or empty", key)
	}
	return val
}

// getEnvOrDefault returns the value of the environment variable or the default value.
func getEnvOrDefault(key, defaultVal string) string {
	if val, ok := os.LookupEnv(key); ok && val != "" {
		return val
	}
	return defaultVal
}

// getEnvAsInt returns the environment variable parsed as int, or the default value.
// Terminates the process if the value is set but cannot be parsed.
func getEnvAsInt(key string, defaultVal int) int {
	val, ok := os.LookupEnv(key)
	if !ok || val == "" {
		return defaultVal
	}
	parsed, err := strconv.Atoi(val)
	if err != nil {
		log.Fatalf("environment variable %s must be a valid integer, got %q: %v", key, val, err)
	}
	return parsed
}

// getEnvAsDuration returns the environment variable parsed as time.Duration, or the default value.
// Terminates the process if the value is set but cannot be parsed.
func getEnvAsDuration(key string, defaultVal time.Duration) time.Duration {
	val, ok := os.LookupEnv(key)
	if !ok || val == "" {
		return defaultVal
	}
	parsed, err := time.ParseDuration(val)
	if err != nil {
		log.Fatalf("environment variable %s must be a valid duration, got %q: %v", key, val, err)
	}
	return parsed
}

// getEnvAsFloat returns the environment variable parsed as float64, or the default value.
// Terminates the process if the value is set but cannot be parsed.
func getEnvAsFloat(key string, defaultVal float64) float64 {
	val, ok := os.LookupEnv(key)
	if !ok || val == "" {
		return defaultVal
	}
	parsed, err := strconv.ParseFloat(val, 64)
	if err != nil {
		log.Fatalf("environment variable %s must be a valid float, got %q: %v", key, val, err)
	}
	return parsed
}

// getEnvAsSlice returns the environment variable split by the separator.
// Returns nil if the variable is not set or empty.
func getEnvAsSlice(key, sep string) []string {
	val, ok := os.LookupEnv(key)
	if !ok || val == "" {
		return nil
	}
	parts := strings.Split(val, sep)
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

// splitAndTrim разбирает список через запятую, отбрасывая пустые элементы.
// Используется для LLM_FALLBACK_MODELS.
func splitAndTrim(value string) []string {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
