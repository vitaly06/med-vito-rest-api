package config

import (
	"os"
	"strconv"
	"strings"
)

// Config holds env for server, DB, Redis, and external APIs.
type Config struct {
	Port        string
	DatabaseURL string
	BaseURL     string
	Production  bool
	AutoMigrate bool

	AIModerationEnabled      bool
	AIModerationPollInterval int
	AIModerationBatchSize    int
	AIVisionEnabled          bool
	AIVisionModel            string
	AITextModel              string
	AIVisionStrict           bool
	YandexFolderID           string
	YandexAPIKey             string

	RedisAddr     string
	RedisPassword string

	MTSBearer       string
	NotisendAPIKey  string
	NotisendProject string

	SMTPHost        string
	SMTPPort        int
	SMTPUser        string
	SMTPPassword    string
	SMTPFrom        string
	SMTPSecure      bool
	SMTPTLSInsecure bool

	S3Endpoint   string
	S3Region     string
	S3Bucket     string
	S3AccessKey  string
	S3SecretKey  string
	S3PublicBase string

	TimewebS3Endpoint      string
	TimewebS3Region        string
	TimewebS3Bucket        string
	TimewebS3AccessKey     string
	TimewebS3SecretKey     string
	TimewebS3RetentionDays int

	TinkoffTerminalKey string
	TinkoffSecretKey   string

	DadataAPIKey string

	CDEKClientID     string
	CDEKClientSecret string
	CDEKAPIBase      string

	VkOAuthClientID     string
	VkOAuthClientSecret string
	VkOAuthRedirectURI  string
	VkOAuthAuthorizeURL string
	VkOAuthTokenURL     string
	VkOAuthUserInfoURL  string
	VkOAuthScope        string
	VkIDEnabled         bool

	TIDClientID     string
	TIDClientSecret string
	TIDRedirectURI  string
	TIDAuthorizeURL string
	TIDTokenURL     string
	TIDUserInfoURL  string
	TIDScope        string

	YandexClientID     string
	YandexClientSecret string
	YandexRedirectURI  string

	DealPlatformFeePercent int
	DealPayoutDelayDays    int
	DealAutoCompleteDays   int
	// DealAllowMockPayment — без Tinkoff POST /deals/:id/pay сразу переводит сделку в PAID (только dev/stage).
	DealAllowMockPayment bool

	ReservationDefaultHours int
	ReservationMaxHours     int
	ReservationMaxActive    int
	ReservationDailyLimit   int
	ReservationBlockDays    int
}

func Load() Config {
	p := os.Getenv("PORT")
	if p == "" {
		p = "3000"
	}
	aiEnabled := strings.ToLower(strings.TrimSpace(os.Getenv("AI_MODERATION_ENABLED")))
	aiModerationEnabled := aiEnabled != "false" && aiEnabled != "0" && aiEnabled != "no"
	aiPollInterval := 30
	if v := strings.TrimSpace(os.Getenv("AI_MODERATION_POLL_INTERVAL_SECONDS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			aiPollInterval = n
		}
	}
	aiBatchSize := 5
	if v := strings.TrimSpace(os.Getenv("AI_MODERATION_BATCH_SIZE")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			aiBatchSize = n
		}
	}
	aiVisionEnabledStr := strings.ToLower(strings.TrimSpace(os.Getenv("AI_VISION_MODERATION_ENABLED")))
	aiVisionEnabled := aiVisionEnabledStr != "false" && aiVisionEnabledStr != "0" && aiVisionEnabledStr != "no"
	aiVisionModel := strings.TrimSpace(os.Getenv("AI_VISION_MODEL"))
	if aiVisionModel == "" {
		aiVisionModel = "qwen3.6-35b-a3b"
	}
	aiVisionStrictStr := strings.ToLower(strings.TrimSpace(os.Getenv("AI_VISION_STRICT")))
	aiVisionStrict := aiVisionStrictStr == "true" || aiVisionStrictStr == "1" || aiVisionStrictStr == "yes"
	base := os.Getenv("BASE_URL")
	if base == "" {
		base = "http://localhost:3000"
	}
	redisPort := os.Getenv("REDIS_PORT")
	if redisPort == "" {
		redisPort = "6379"
	}
	redisHost := os.Getenv("REDIS_HOST")
	if redisHost == "" {
		redisHost = "redis"
	}
	smtpPort := 587
	if v := os.Getenv("SMTP_PORT"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			smtpPort = n
		}
	}
	sec := strings.ToLower(strings.TrimSpace(os.Getenv("SMTP_SECURE")))
	smtpSecure := sec == "true" || sec == "1" || sec == "yes"
	smtpTLSInsecure := strings.ToLower(strings.TrimSpace(os.Getenv("SMTP_TLS_INSECURE"))) == "true" ||
		strings.TrimSpace(os.Getenv("SMTP_TLS_INSECURE")) == "1"
	feePercent := 0
	if v := strings.TrimSpace(os.Getenv("DEAL_PLATFORM_FEE_PERCENT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			feePercent = n
		}
	}
	payoutDelay := 1
	if v := strings.TrimSpace(os.Getenv("DEAL_PAYOUT_DELAY_DAYS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			payoutDelay = n
		}
	}
	autoComplete := 14
	if v := strings.TrimSpace(os.Getenv("DEAL_AUTO_COMPLETE_DAYS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			autoComplete = n
		}
	}
	cdekBase := strings.TrimSpace(os.Getenv("CDEK_API_BASE"))
	if cdekBase == "" {
		cdekBase = "https://api.cdek.ru/v2"
	}
	resDefaultHours := 24
	if v := strings.TrimSpace(os.Getenv("RESERVATION_DEFAULT_HOURS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			resDefaultHours = n
		}
	}
	resMaxHours := 72
	if v := strings.TrimSpace(os.Getenv("RESERVATION_MAX_HOURS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			resMaxHours = n
		}
	}
	resMaxActive := 5
	if v := strings.TrimSpace(os.Getenv("RESERVATION_MAX_ACTIVE")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			resMaxActive = n
		}
	}
	resDailyLimit := 3
	if v := strings.TrimSpace(os.Getenv("RESERVATION_DAILY_LIMIT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			resDailyLimit = n
		}
	}
	resBlockDays := 7
	if v := strings.TrimSpace(os.Getenv("RESERVATION_BLOCK_DAYS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			resBlockDays = n
		}
	}
	vkAuthorize := strings.TrimSpace(os.Getenv("VK_OAUTH_AUTHORIZE_URL"))
	if vkAuthorize == "" {
		vkAuthorize = "https://oauth.vk.com/authorize"
	}
	vkToken := strings.TrimSpace(os.Getenv("VK_OAUTH_TOKEN_URL"))
	if vkToken == "" {
		vkToken = "https://oauth.vk.com/access_token"
	}
	vkUserinfo := strings.TrimSpace(os.Getenv("VK_OAUTH_USERINFO_URL"))
	if vkUserinfo == "" {
		vkUserinfo = "https://api.vk.com/method/users.get"
	}
	vkScope := strings.TrimSpace(os.Getenv("VK_OAUTH_SCOPE"))
	if vkScope == "" {
		vkScope = "email"
	}
	vkIDEnabled := strings.ToLower(strings.TrimSpace(os.Getenv("VK_ID_ENABLED")))
	vkIDMode := vkIDEnabled == "1" || vkIDEnabled == "true" || vkIDEnabled == "yes"
	if vkIDMode {
		if strings.TrimSpace(os.Getenv("VK_OAUTH_AUTHORIZE_URL")) == "" || vkAuthorize == "https://oauth.vk.com/authorize" {
			vkAuthorize = "https://id.vk.com/authorize"
		}
		if strings.TrimSpace(os.Getenv("VK_OAUTH_TOKEN_URL")) == "" || vkToken == "https://oauth.vk.com/access_token" {
			vkToken = "https://id.vk.com/oauth2/auth"
		}
		if strings.TrimSpace(os.Getenv("VK_OAUTH_USERINFO_URL")) == "" || vkUserinfo == "https://api.vk.com/method/users.get" {
			vkUserinfo = "https://id.vk.com/oauth2/user_info"
		}
	}

	tidAuthorize := strings.TrimSpace(os.Getenv("TID_AUTHORIZE_URL"))
	if tidAuthorize == "" {
		tidAuthorize = "https://id.tbank.ru/auth/authorize"
	}
	tidToken := strings.TrimSpace(os.Getenv("TID_TOKEN_URL"))
	if tidToken == "" {
		tidToken = "https://id.tbank.ru/auth/token"
	}
	tidUserinfo := strings.TrimSpace(os.Getenv("TID_USERINFO_URL"))
	if tidUserinfo == "" {
		tidUserinfo = "https://id.tbank.ru/userinfo"
	}
	tidScope := strings.TrimSpace(os.Getenv("TID_SCOPE"))
	if tidScope == "" {
		tidScope = "openid email phone profile"
	}

	twRetention := 30
	if v := strings.TrimSpace(os.Getenv("TIMEWEB_S3_RETENTION_DAYS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			twRetention = n
		}
	}

	return Config{
		Port:        p,
		DatabaseURL: os.Getenv("DATABASE_URL"),
		BaseURL:     strings.TrimRight(base, "/"),
		Production:  strings.ToLower(os.Getenv("NODE_ENV")) == "production",
		AutoMigrate: strings.ToLower(strings.TrimSpace(firstNonEmpty(os.Getenv("AUTO_MIGRATE"), "true"))) != "false",

		AIModerationEnabled:      aiModerationEnabled,
		AIModerationPollInterval: aiPollInterval,
		AIModerationBatchSize:    aiBatchSize,
		AIVisionEnabled:          aiVisionEnabled,
		AIVisionModel:            aiVisionModel,
		AITextModel:              firstNonEmpty(strings.TrimSpace(os.Getenv("AI_TEXT_MODEL")), "yandexgpt-lite/latest"),
		AIVisionStrict:           aiVisionStrict,
		YandexFolderID:           strings.TrimSpace(os.Getenv("YANDEX_FOLDER_ID")),
		YandexAPIKey:             strings.TrimSpace(os.Getenv("YANDEX_API_KEY")),

		RedisAddr:     redisHost + ":" + redisPort,
		RedisPassword: os.Getenv("REDIS_PASSWORD"),

		MTSBearer:       os.Getenv("MTS_TOKEN"),
		NotisendAPIKey:  os.Getenv("NOTISEND_API_KEY"),
		NotisendProject: firstNonEmpty(os.Getenv("NOTISEND_PROJECT"), "torgui_sam"),

		SMTPHost:        os.Getenv("SMTP_HOST"),
		SMTPPort:        smtpPort,
		SMTPUser:        os.Getenv("SMTP_USER"),
		SMTPPassword:    os.Getenv("SMTP_PASSWORD"),
		SMTPFrom:        os.Getenv("SMTP_FROM"),
		SMTPSecure:      smtpSecure,
		SMTPTLSInsecure: smtpTLSInsecure,

		S3Endpoint:   firstNonEmpty(os.Getenv("S3_ENDPOINT"), "https://s3.ru1.storage.beget.cloud"),
		S3Region:     firstNonEmpty(os.Getenv("S3_REGION"), "ru1"),
		S3Bucket:     os.Getenv("S3_BUCKET_NAME"),
		S3AccessKey:  os.Getenv("S3_ACCESS_KEY"),
		S3SecretKey:  os.Getenv("S3_SECRET_KEY"),
		S3PublicBase: firstNonEmpty(os.Getenv("S3_PUBLIC_BASE"), os.Getenv("S3_ENDPOINT")),

		TimewebS3Endpoint:      firstNonEmpty(os.Getenv("TIMEWEB_S3_ENDPOINT"), "https://s3.twcstorage.ru"),
		TimewebS3Region:        firstNonEmpty(os.Getenv("TIMEWEB_S3_REGION"), "ru-1"),
		TimewebS3Bucket:        strings.TrimSpace(os.Getenv("TIMEWEB_S3_BUCKET_NAME")),
		TimewebS3AccessKey:     strings.TrimSpace(os.Getenv("TIMEWEB_S3_ACCESS_KEY")),
		TimewebS3SecretKey:     strings.TrimSpace(os.Getenv("TIMEWEB_S3_SECRET_KEY")),
		TimewebS3RetentionDays: twRetention,

		TinkoffTerminalKey: strings.TrimSpace(os.Getenv("TINKOFF_TERMINAL_KEY")),
		TinkoffSecretKey:   strings.TrimSpace(os.Getenv("TINKOFF_SECRET_KEY")),

		DadataAPIKey: strings.TrimSpace(os.Getenv("DADATA_API_KEY")),

		CDEKClientID:     strings.TrimSpace(os.Getenv("CDEK_CLIENT_ID")),
		CDEKClientSecret: strings.TrimSpace(os.Getenv("CDEK_CLIENT_SECRET")),
		CDEKAPIBase:      cdekBase,

		VkOAuthClientID:     strings.TrimSpace(os.Getenv("VK_OAUTH_CLIENT_ID")),
		VkOAuthClientSecret: strings.TrimSpace(os.Getenv("VK_OAUTH_CLIENT_SECRET")),
		VkOAuthRedirectURI:  strings.TrimSpace(os.Getenv("VK_OAUTH_REDIRECT_URI")),
		VkOAuthAuthorizeURL: vkAuthorize,
		VkOAuthTokenURL:     vkToken,
		VkOAuthUserInfoURL:  vkUserinfo,
		VkOAuthScope:        vkScope,
		VkIDEnabled:         vkIDMode,

		TIDClientID:     strings.TrimSpace(os.Getenv("TID_CLIENT_ID")),
		TIDClientSecret: strings.TrimSpace(os.Getenv("TID_CLIENT_SECRET")),
		TIDRedirectURI:  strings.TrimSpace(os.Getenv("TID_REDIRECT_URI")),
		TIDAuthorizeURL: tidAuthorize,
		TIDTokenURL:     tidToken,
		TIDUserInfoURL:  tidUserinfo,
		TIDScope:        tidScope,

		YandexClientID:     strings.TrimSpace(os.Getenv("YANDEX_OAUTH_CLIENT_ID")),
		YandexClientSecret: strings.TrimSpace(os.Getenv("YANDEX_OAUTH_CLIENT_SECRET")),
		YandexRedirectURI:  strings.TrimSpace(os.Getenv("YANDEX_OAUTH_REDIRECT_URI")),

		DealPlatformFeePercent: feePercent,
		DealPayoutDelayDays:    payoutDelay,
		DealAutoCompleteDays:   autoComplete,
		DealAllowMockPayment:   envTruthy(os.Getenv("DEAL_ALLOW_MOCK_PAYMENT")),

		ReservationDefaultHours: resDefaultHours,
		ReservationMaxHours:     resMaxHours,
		ReservationMaxActive:    resMaxActive,
		ReservationDailyLimit:   resDailyLimit,
		ReservationBlockDays:    resBlockDays,
	}
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return b
}

func envTruthy(raw string) bool {
	v := strings.ToLower(strings.TrimSpace(raw))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}
