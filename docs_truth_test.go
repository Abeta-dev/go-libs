// SPDX-License-Identifier: MIT

package golibs_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDocumentationCatalogMatchesExportedAPIs(t *testing.T) {
	t.Parallel()

	for _, assertion := range []struct {
		packageName string
		document    string
		exports     []string
	}{
		{
			packageName: "sliceutil",
			document:    "README.md",
			exports:     []string{"Reduce", "GroupBy", "Chunk", "Unique", "Flatten", "First"},
		},
		{
			packageName: "maputil",
			document:    "README.md",
			exports:     []string{"Merge", "Filter"},
		},
		{
			packageName: "idempotency",
			document:    "README.md",
			exports:     []string{"NewMemoryStore", "Store", "WithKeyScope", "WithMaxResponseBytes"},
		},
		{
			packageName: "idempotency/pgstore",
			document:    "README.md",
			exports:     []string{"New", "Store", "DBTX", "Option", "WithLockTTL", "WithResponseTTL", "WithTableName", "WithNowFunc", "SchemaDDL"},
		},
		{
			packageName: "idempotency/pgstore",
			document:    "idempotency/pgstore/README.md",
			exports:     []string{"New", "Store", "DBTX", "Option", "WithLockTTL", "WithResponseTTL", "WithTableName", "WithNowFunc", "SchemaDDL"},
		},
		{
			packageName: "ratelimit",
			document:    "README.md",
			exports:     []string{"RealIPStrict", "StrictRealIPOptions", "RealIPWithOptions", "WithTrustedPlatformHeader", "WithServerlessPlatformHeader", "WithStrictXFFSuffix", "WithIgnoreXRealIP", "WithIPv6PrefixMask", "WithMaxKeys", "MaxKeysSetter", "WithKeyFunc", "WithOnLimitHandler", "WithLimitHeaders", "NewWithLimiterOptions"},
		},
		{
			packageName: "ratelimit",
			document:    "ratelimit/README.md",
			exports:     []string{"RealIPStrict", "StrictRealIPOptions", "RealIPWithOptions", "WithTrustedPlatformHeader", "WithServerlessPlatformHeader", "WithStrictXFFSuffix", "WithIgnoreXRealIP", "WithIPv6PrefixMask", "WithMaxKeys", "MaxKeysSetter", "WithKeyFunc", "WithOnLimitHandler", "WithLimitHeaders", "NewWithLimiterOptions"},
		},
		{
			packageName: "recovery",
			document:    "README.md",
			exports:     []string{"Middleware", "WithLogger", "WithPanicHook", "WithErrorWriter", "WithDisableDefaultLog"},
		},
		{
			packageName: "piimask",
			document:    "README.md",
			exports:     []string{"MaskPersonName", "MaskIdentifier", "HashClientIP", "ScrubOTPsAndSecrets", "ScrubText", "ScrubTextWithOptions", "ScrubOption", "ScrubCategory", "WithPlaceholder", "WithCategoryPlaceholder", "WithRedactContactLinks", "ScrubMap"},
		},
		{
			packageName: "piimask",
			document:    "piimask/README.md",
			exports:     []string{"MaskPersonName", "MaskIdentifier", "HashClientIP", "ScrubOTPsAndSecrets", "ScrubText", "ScrubTextWithOptions", "ScrubOption", "ScrubCategory", "CategoryContactLink", "CategoryEmail", "CategoryNumericID", "CategoryOTPOrSecret", "CategoryPhone", "CategoryTaxID", "WithPlaceholder", "WithCategoryPlaceholder", "WithRedactContactLinks", "ScrubMap"},
		},
		{
			packageName: "hmacauth",
			document:    "README.md",
			exports:     []string{"SignRequest", "VerifySignature", "NonceStore", "NewNonceStore", "IsPrivateOrTailscaleIP", "Config", "NewMiddleware"},
		},
		{
			packageName: "hmacauth",
			document:    "hmacauth/README.md",
			exports:     []string{"SignRequest", "VerifySignature", "NonceStore", "NewNonceStore", "IsPrivateOrTailscaleIP", "NewMiddleware"},
		},
		{
			packageName: "deltasync",
			document:    "README.md",
			exports:     []string{"Record", "MergeStats", "MergeResult", "MergeLWW", "PruneTombstones"},
		},
		{
			packageName: "deltasync",
			document:    "deltasync/README.md",
			exports:     []string{"Record", "MergeLWW", "PruneTombstones"},
		},
		{
			packageName: "reverseproxy",
			document:    "README.md",
			exports:     []string{"Route", "Config", "Proxy", "New"},
		},
		{
			packageName: "reverseproxy",
			document:    "reverseproxy/README.md",
			exports:     []string{"New"},
		},
		{
			packageName: "ginmw",
			document:    "README.md",
			exports:     []string{"EdgeCache", "EdgeCacheWithConfig", "EdgeCacheConfig"},
		},
		{
			packageName: "ginmw",
			document:    "ginmw/README.md",
			exports:     []string{"EdgeCache", "EdgeCacheWithConfig", "EdgeCacheConfig"},
		},
		{
			packageName: "tenantguard",
			document:    "README.md",
			exports:     []string{"RequireTenant", "Config", "Principal", "MembershipChecker", "MembershipResolver", "MembershipResolverFunc", "WithMembershipResolver", "MembershipResolverFromContext", "WithTenantID", "TenantIDFromContext"},
		},
		{
			packageName: "tenantguard",
			document:    "tenantguard/README.md",
			exports:     []string{"RequireTenant", "Config", "Principal", "MembershipChecker", "MembershipResolver", "MembershipResolverFunc", "WithMembershipResolver", "MembershipResolverFromContext", "WithTenantID", "TenantIDFromContext"},
		},
		{
			packageName: "cryptoutil",
			document:    "README.md",
			exports:     []string{"Keyring", "NewKeyring", "DeriveKeyHKDF", "FieldCipher", "NewFieldCipher", "ConstantTimeEqual", "SignHMACSHA256Hex", "VerifyHMACSHA256Hex", "SignHMACSHA256Base64", "VerifyHMACSHA256Base64", "SignedTokenCodec", "NewSignedTokenCodec"},
		},
		{
			packageName: "httputil",
			document:    "README.md",
			exports:     []string{"DecodeJSON", "DecodeOptionalJSON", "DecodeJSONOptions", "DefaultMaxJSONBodyBytes", "ErrEmptyBody", "ErrBodyTooLarge", "ErrUnknownField", "ErrNullBody", "ErrTrailingData", "ErrInvalidJSON", "NewCORSApplier", "MergeVaryHeaders", "HTTPSPreviewOriginPattern", "MatchCORSOrigin", "ValidateSafeURL", "IsSafeHTTPURL", "IsSafeHTTPSURL", "SanitizeFilename", "FormatContentDisposition"},
		},
		{
			packageName: "httputil",
			document:    "httputil/README.md",
			exports:     []string{"DecodeJSON", "DecodeOptionalJSON", "DecodeJSONOptions", "DefaultMaxJSONBodyBytes", "ErrEmptyBody", "ErrBodyTooLarge", "ErrUnknownField", "ErrNullBody", "ErrTrailingData", "ErrInvalidJSON", "CORS", "CORSConfig", "NewCORSApplier", "MergeVaryHeaders", "HTTPSPreviewOriginPattern", "MatchCORSOrigin"},
		},
		{
			packageName: "loopbackguard",
			document:    "README.md",
			exports:     []string{"ValidateLoopbackAddr", "IsLoopbackRemoteAddr"},
		},
		{
			packageName: "loopbackguard",
			document:    "loopbackguard/README.md",
			exports:     []string{"ValidateLoopbackAddr", "IsLoopbackRemoteAddr"},
		},
		{
			packageName: "sse",
			document:    "README.md",
			exports:     []string{"Hub", "NewHub", "WithMaxSilentPerKey", "WithEvictOldest", "WithEvictEvent", "WithSlowConsumerPolicy", "SlowConsumerDrop", "SlowConsumerClose", "WithMonotonicEventIDs", "WithEventIDPrefix", "WithMaxForKey", "WithSilentMaxForKey", "WithClientID"},
		},
		{
			packageName: "sse",
			document:    "sse/README.md",
			exports:     []string{"Hub", "NewHub", "WithMaxSilentPerKey", "WithEvictOldest", "WithEvictEvent", "WithSlowConsumerPolicy", "WithMonotonicEventIDs", "WithEventIDPrefix", "WithMaxForKey", "WithSilentMaxForKey", "WithClientID"},
		},
		{
			packageName: "securityheaders",
			document:    "README.md",
			exports:     []string{"WithFrameOptionsResolver", "WithDisableFrameOptions", "WithCOOP", "WithHSTSOnlyOverHTTPS", "WithDisableXSSProtection", "WithCSPResolver"},
		},
		{
			packageName: "securityheaders",
			document:    "securityheaders/README.md",
			exports:     []string{"WithFrameOptionsResolver", "WithDisableFrameOptions", "WithCOOP", "WithHSTSOnlyOverHTTPS", "WithDisableXSSProtection", "WithCSPResolver"},
		},
		{
			packageName: "health",
			document:    "README.md",
			exports:     []string{"BuildInfo", "WithBuildInfo", "WithMetadata", "WithTimeout", "WithRedactErrors"},
		},
		{
			packageName: "health",
			document:    "health/README.md",
			exports:     []string{"BuildInfo", "WithBuildInfo", "WithMetadata", "WithTimeout", "WithRedactErrors"},
		},
		{
			packageName: "compress",
			document:    "README.md",
			exports:     []string{"Middleware", "New", "WithSkipFunc"},
		},
		{
			packageName: "compress",
			document:    "compress/README.md",
			exports:     []string{"New", "WithSkipFunc"},
		},
		{
			packageName: "httpclient",
			document:    "README.md",
			exports:     []string{"WithIdempotentRetryOnly", "AttemptInfo", "WithOnAttempt", "ErrBatchThrottled", "BatchThrottleGuard", "NewBatchThrottleGuard", "WithBatchThrottleGuard", "BatchThrottleGuardFromContext"},
		},
		{
			packageName: "httpclient",
			document:    "httpclient/README.md",
			exports:     []string{"WithIdempotentRetryOnly", "AttemptInfo", "WithOnAttempt", "ErrBatchThrottled", "BatchThrottleGuard", "NewBatchThrottleGuard", "WithBatchThrottleGuard", "BatchThrottleGuardFromContext"},
		},
		{
			packageName: "budgetguard",
			document:    "README.md",
			exports:     []string{"MicrosPerUnit", "ErrBudgetExceeded", "ErrInvalidAmount", "Option", "WithClock", "Snapshot", "Guard", "New", "USDToMicros"},
		},
		{
			packageName: "budgetguard",
			document:    "budgetguard/README.md",
			exports:     []string{"MicrosPerUnit", "ErrBudgetExceeded", "ErrInvalidAmount", "Option", "WithClock", "Snapshot", "Guard", "New", "USDToMicros"},
		},
		{
			packageName: "pagination",
			document:    "README.md",
			exports:     []string{"TimeIDCursor", "EncodeTimeIDCursor", "DecodeTimeIDCursor", "ErrInvalidCursor"},
		},
		{
			packageName: "pagination",
			document:    "pagination/README.md",
			exports:     []string{"TimeIDCursor", "EncodeTimeIDCursor", "DecodeTimeIDCursor", "ErrInvalidCursor"},
		},
		{
			packageName: "cache",
			document:    "README.md",
			exports:     []string{"FetchStatusStale", "WithMaxSWRConcurrency", "WithSWRRefreshTimeout"},
		},
		{
			packageName: "cache",
			document:    "cache/README.md",
			exports:     []string{"FetchStatusStale", "WithMaxSWRConcurrency", "WithSWRRefreshTimeout"},
		},
		{
			packageName: "fieldcrypto",
			document:    "README.md",
			exports:     []string{"Keyring", "NewKeyring", "WithLegacyKey", "WithInfo", "WithEncInfo", "WithMACInfo", "WithMACKey", "WithBlindIndexDerivator", "WithBlindIndexNormalizer", "WithEncoding", "WithEmptyPassthrough", "WithBlindIndexEmptyPassthrough", "WithVersionPrefix"},
		},
		{
			packageName: "fieldcrypto",
			document:    "fieldcrypto/README.md",
			exports:     []string{"NewKeyring", "WithLegacyKey", "WithInfo", "WithEncInfo", "WithMACInfo", "WithMACKey", "WithBlindIndexDerivator", "WithBlindIndexNormalizer", "WithEncoding", "WithEmptyPassthrough", "WithBlindIndexEmptyPassthrough", "WithVersionPrefix"},
		},
		{
			packageName: "urlguard",
			document:    "README.md",
			exports:     []string{"Validate", "Clean", "IsBlockedIP", "SafeDialContext", "SafeDialFunc", "ResolveAndValidateIPs", "SafeCheckRedirect", "WithAllowSingleLabelHost", "WithStripSensitiveHeadersOnRedirect", "WithResolver", "WithMaxRedirects"},
		},
		{
			packageName: "urlguard",
			document:    "urlguard/README.md",
			exports:     []string{"Validate", "Clean", "IsBlockedIP", "SafeDialContext", "SafeDialFunc", "ResolveAndValidateIPs", "SafeCheckRedirect", "WithAllowSingleLabelHost", "WithStripSensitiveHeadersOnRedirect", "WithResolver", "WithMaxRedirects"},
		},
		{
			packageName: "markdownutil",
			document:    "README.md",
			exports:     []string{"Link", "LinkValidator", "DefaultLinkValidator", "SanitizeLinks", "ExtractLinks"},
		},
		{
			packageName: "markdownutil",
			document:    "markdownutil/README.md",
			exports:     []string{"Link", "LinkValidator", "DefaultLinkValidator", "SanitizeLinks", "ExtractLinks"},
		},
		{
			packageName: "configlayer",
			document:    "README.md",
			exports:     []string{"MergePolicy", "PolicyPositiveCap", "IntRule", "Int64Rule", "BoolRule", "StringRule", "Layer", "Resolution", "ResolveInt", "ResolveInt64", "ResolveBool", "ResolveString"},
		},
		{
			packageName: "configlayer",
			document:    "configlayer/README.md",
			exports:     []string{"PolicyPositiveCap", "IntRule", "Int64Rule", "BoolRule", "StringRule", "Layer", "Resolution", "ResolveInt", "ResolveInt64", "ResolveBool", "ResolveString"},
		},
		{
			packageName: "geoutil",
			document:    "README.md",
			exports:     []string{"EarthRadiusMeters", "Point", "HaversineMeters", "BearingDegrees", "CircularGeofence", "GeofenceMatch", "EvaluateCircular", "PointInPolygon", "EstimateETAMinutes"},
		},
		{
			packageName: "geoutil",
			document:    "geoutil/README.md",
			exports:     []string{"EarthRadiusMeters", "Point", "HaversineMeters", "BearingDegrees", "CircularGeofence", "GeofenceMatch", "EvaluateCircular", "PointInPolygon", "EstimateETAMinutes"},
		},
		{
			packageName: "csvimport",
			document:    "README.md",
			exports:     []string{"NormalizeHeader", "ColumnSpec", "Options", "DefaultOptions", "Row", "Result", "Parse", "ParseWithOptions", "WithLazyQuotes", "WithTruncateOnRowLimit"},
		},
		{
			packageName: "csvimport",
			document:    "csvimport/README.md",
			exports:     []string{"NormalizeHeader", "ColumnSpec", "Options", "DefaultOptions", "Row", "Result", "Parse", "ParseWithOptions", "WithLazyQuotes", "WithTruncateOnRowLimit"},
		},
		{
			packageName: "spacedrep",
			document:    "README.md",
			exports:     []string{"Rating", "State", "CardState", "Config", "DefaultConfig", "Retrievability", "Next"},
		},
		{
			packageName: "spacedrep",
			document:    "spacedrep/README.md",
			exports:     []string{"Rating", "State", "CardState", "Config", "DefaultConfig", "Retrievability", "Next"},
		},
		{
			packageName: "timeutil",
			document:    "README.md",
			exports:     []string{"DateOnly", "ParseISODate", "CalendarDaysBetween", "FiscalYearRange"},
		},
		{
			packageName: "stringutil",
			document:    "README.md",
			exports:     []string{"FirstNonEmpty", "NullIfBlank", "PrefixedID"},
		},
		{
			packageName: "featureflag",
			document:    "README.md",
			exports:     []string{"Source", "Flag", "Override", "Decision", "Store", "MemoryStore", "NewMemoryStore", "Option", "WithTTL", "WithNow", "Registry", "NewRegistry", "Bucket"},
		},
		{
			packageName: "featureflag",
			document:    "featureflag/README.md",
			exports:     []string{"Store", "MemoryStore", "NewMemoryStore", "WithTTL", "WithNow", "Registry", "NewRegistry", "Bucket"},
		},
		{
			packageName: "httpmw",
			document:    "README.md",
			exports:     []string{"ErrorWriter", "NewMetricsTracker", "WithServiceName", "WithRuntimeMetrics", "WithSkipFunc", "WithMetricsRouteResolver", "MetricsSnapshot", "LoopbackOnly", "EdgeCache", "EdgeCacheWithConfig", "EdgeCacheConfig", "ShouldEdgeCacheResponse", "ShouldEdgeCacheResponseWithConfig", "Idempotency", "NewMemoryIdempotencyStore", "WithSkipPaths", "WithRouteResolver", "WithMinStatus", "WithSlowThreshold", "WithMembershipChecker", "WithMembershipResolver", "WithBypassRoles", "WithTenantErrorWriter", "RequirePermissionWithOptions", "FeatureGateConfig", "RequireFeature", "ImpersonationGuardConfig", "ImpersonationGuard", "WithRecoveryErrorWriter"},
		},
		{
			packageName: "httpmw",
			document:    "httpmw/README.md",
			exports:     []string{"ErrorWriter", "NewMetricsTracker", "WithServiceName", "WithRuntimeMetrics", "WithSkipFunc", "WithMetricsRouteResolver", "MetricsSnapshot", "LoopbackOnly", "EdgeCache", "EdgeCacheWithConfig", "EdgeCacheConfig", "ShouldEdgeCacheResponse", "ShouldEdgeCacheResponseWithConfig", "Idempotency", "NewMemoryIdempotencyStore", "WithSkipPaths", "WithRouteResolver", "WithMinStatus", "WithSlowThreshold", "WithMembershipChecker", "WithMembershipResolver", "WithBypassRoles", "WithTenantErrorWriter", "RequirePermissionWithOptions", "FeatureGateConfig", "RequireFeature", "ImpersonationGuardConfig", "ImpersonationGuard", "WithRecoveryErrorWriter"},
		},
		{
			packageName: "ginmw",
			document:    "README.md",
			exports:     []string{"FeatureGateConfig", "RequireFeature", "ImpersonationGuardConfig", "ImpersonationGuard", "MetricsSnapshot", "WithRuntimeMetrics", "WithSkipFunc", "WithMetricsRouteResolver", "GlobalRateLimitWithOptions", "AuthRateLimitWithOptions", "RateLimitWithLimiterOptions"},
		},
		{
			packageName: "ginmw",
			document:    "ginmw/README.md",
			exports:     []string{"FeatureGateConfig", "RequireFeature", "ImpersonationGuardConfig", "ImpersonationGuard", "WithRuntimeMetrics", "WithSkipFunc", "WithMetricsRouteResolver", "GlobalRateLimitWithOptions", "AuthRateLimitWithOptions", "RateLimitWithLimiterOptions"},
		},
		{
			packageName: "impersonation",
			document:    "README.md",
			exports:     []string{"Mode", "ModeReadOnly", "ModeFull", "Session", "Policy", "Decision", "WithSession", "SessionFromContext", "DefaultPolicy", "EffectiveMode", "NormalizePath", "EvaluateRequest", "ErrMutationBlocked", "ErrPathBlocked", "ErrSessionExpired", "ErrInvalidMode", "ErrPathTraversal"},
		},
		{
			packageName: "impersonation",
			document:    "impersonation/README.md",
			exports:     []string{"ModeReadOnly", "ModeFull", "Session", "Policy", "WithSession", "SessionFromContext", "DefaultPolicy", "EffectiveMode", "NormalizePath", "EvaluateRequest", "ErrPathTraversal"},
		},
		{
			packageName: "env",
			document:    "README.md",
			exports:     []string{"String", "Int", "Float64", "Bool", "Duration", "Slice", "MustString", "MustInt", "LoadDotEnv", "LoadDotEnvOverload", "ParseDotEnv"},
		},
		{
			packageName: "fileguard",
			document:    "README.md",
			exports:     []string{"Verify", "New", "Verifier", "Result", "StripImageMetadata", "WithMaxZipEntries", "WithMaxUncompressedBytes", "WithMaxZipEntryBytes", "WithImagePolyglotScanBytes", "WithTextMarkupPrefixBytes", "WithMaxCompressionRatio", "WithAllowExternalOOXMLHyperlinks", "WithAllowLegacySingleByteCSV", "WithAllowLegacyOLE2", "ErrUnsafeContent", "ErrZipBomb", "ErrMacroDetected", "ErrPathTraversal", "ErrMIMEMismatch", "ErrEmptyPayload", "ErrMalformedImage"},
		},
		{
			packageName: "fileguard",
			document:    "fileguard/README.md",
			exports:     []string{"Verify", "New", "Verifier", "Result", "StripImageMetadata", "WithMaxZipEntries", "WithMaxUncompressedBytes", "WithMaxZipEntryBytes", "WithImagePolyglotScanBytes", "WithTextMarkupPrefixBytes", "WithMaxCompressionRatio", "WithAllowExternalOOXMLHyperlinks", "WithAllowLegacySingleByteCSV", "WithAllowLegacyOLE2", "ErrUnsafeContent", "ErrZipBomb", "ErrMacroDetected", "ErrPathTraversal", "ErrMIMEMismatch", "ErrEmptyPayload", "ErrMalformedImage"},
		},
		{
			packageName: "oauthstate",
			document:    "README.md",
			exports:     []string{"PKCEPair", "GeneratePKCE", "VerifyPKCE", "Sealer", "NewSealer", "WithNowFunc", "StateStore", "HashState", "MemoryStateStore", "NewMemoryStateStore", "WithStoreClock", "WithMaxEntries", "SealedStore", "NewSealedStore", "RedactError", "BuildSafeCallbackRedirect", "ErrStateNotFound", "ErrStoreFull", "ErrInvalidCallbackURL", "ClassifyOAuthError", "IsPermanentOAuthError"},
		},
		{
			packageName: "oauthstate",
			document:    "oauthstate/README.md",
			exports:     []string{"PKCEPair", "GeneratePKCE", "VerifyPKCE", "Sealer", "NewSealer", "WithNowFunc", "StateStore", "HashState", "MemoryStateStore", "NewMemoryStateStore", "WithStoreClock", "WithMaxEntries", "SealedStore", "NewSealedStore", "RedactError", "BuildSafeCallbackRedirect", "ErrStateNotFound", "ErrStoreFull", "ErrInvalidCallbackURL", "ClassifyOAuthError", "IsPermanentOAuthError"},
		},
		{
			packageName: "obsring",
			document:    "README.md",
			exports:     []string{"Ring", "NewRing", "RouteStats", "RuntimeStats", "DiagnosticsSnapshot", "Recorder", "NewRecorder", "WithMaxRoutes", "WithRouteWindowSize", "WithMaxEvents", "WithClock", "LogEntry", "SpanEntry", "Hub", "NewHub", "HubSnapshot", "WithLogCapacity", "WithSpanCapacity", "WithRecorderOptions", "WithHubClock"},
		},
		{
			packageName: "obsring",
			document:    "obsring/README.md",
			exports:     []string{"Ring", "NewRing", "RouteStats", "RuntimeStats", "DiagnosticsSnapshot", "Recorder", "NewRecorder", "WithMaxRoutes", "WithRouteWindowSize", "WithMaxEvents", "WithClock", "LogEntry", "SpanEntry", "Hub", "NewHub", "HubSnapshot", "WithLogCapacity", "WithSpanCapacity", "WithRecorderOptions", "WithHubClock"},
		},
		{
			packageName: "tokenmgr",
			document:    "README.md",
			exports:     []string{"Manager", "New", "Token", "RefreshFunc", "WithRefreshBefore", "WithMaxKeys", "WithClock"},
		},
		{
			packageName: "tokenmgr",
			document:    "tokenmgr/README.md",
			exports:     []string{"Manager", "New", "Token", "RefreshFunc", "WithRefreshBefore", "WithMaxKeys", "WithClock"},
		},
		{
			packageName: "revocation",
			document:    "README.md",
			exports:     []string{"Backend", "MemoryBackend", "NewMemoryBackend", "Checker", "NewChecker", "WithPositiveTTL", "WithNegativeTTL", "WithMaxEntries", "WithFailOpen"},
		},
		{
			packageName: "revocation",
			document:    "revocation/README.md",
			exports:     []string{"Backend", "MemoryBackend", "NewMemoryBackend", "Checker", "NewChecker", "WithPositiveTTL", "WithNegativeTTL", "WithMaxEntries", "WithFailOpen"},
		},
		{
			packageName: "batcher",
			document:    "README.md",
			exports:     []string{"Batcher", "New", "FlushFunc", "OverflowPolicy", "DropOldest", "DropNewest", "Block", "WithFlushSize", "WithFlushInterval", "WithMaxBuffer", "WithOverflowPolicy", "WithOnError", "WithClock"},
		},
		{
			packageName: "batcher",
			document:    "batcher/README.md",
			exports:     []string{"Batcher", "New", "FlushFunc", "OverflowPolicy", "DropOldest", "DropNewest", "Block", "WithFlushSize", "WithFlushInterval", "WithMaxBuffer", "WithOverflowPolicy", "WithOnError", "WithClock"},
		},
		{
			packageName: "runtimesettings",
			document:    "README.md",
			exports:     []string{"Source", "MapSource", "FuncSource", "WritableSource", "WritableMapSource", "NewWritableMapSource", "Store", "New", "WithTTL", "WithClock", "Kind", "Definition", "Entry", "Registry", "NewRegistry", "NewHTTPHandler", "HTTPOption", "WithActorFunc", "WithMaxBodyBytes"},
		},
		{
			packageName: "runtimesettings",
			document:    "runtimesettings/README.md",
			exports:     []string{"Source", "MapSource", "FuncSource", "WritableSource", "WritableMapSource", "NewWritableMapSource", "Store", "New", "WithTTL", "WithClock", "Kind", "KindInt", "KindFloat", "KindBool", "KindString", "KindDuration", "KindEnum", "RedactedValue", "Definition", "Entry", "Registry", "NewRegistry", "ErrNilStore", "ErrUnknownKey", "ErrInvalidDefinition", "ErrInvalidValue", "ErrReadOnlySource", "DefaultMaxHTTPBodyBytes", "HTTPOption", "WithActorFunc", "WithMaxBodyBytes", "NewHTTPHandler"},
		},
		{
			packageName: "idgen",
			document:    "README.md",
			exports:     []string{"New", "MustNew", "Validate", "Split", "Alphabet", "WithEntropyBytes", "WithSeparator", "WithReader"},
		},
		{
			packageName: "idgen",
			document:    "idgen/README.md",
			exports:     []string{"New", "MustNew", "Validate", "Split", "Alphabet", "WithEntropyBytes", "WithSeparator", "WithReader"},
		},
		{
			packageName: "buildinfo",
			document:    "README.md",
			exports:     []string{"Info", "Current", "Merge"},
		},
		{
			packageName: "buildinfo",
			document:    "buildinfo/README.md",
			exports:     []string{"Info", "Current", "Merge"},
		},
		{
			packageName: "cacheepoch",
			document:    "README.md",
			exports:     []string{"DefaultHeaderName", "Epochs", "FormatHeader", "FormatGlobalHeader", "ParseHeader", "ErrInvalidHeader", "Store", "MemoryStore", "NewMemoryStore", "Service", "NewService", "WithTTL", "WithMaxEntries", "WithClock", "WithReadTimeout", "WithOnError", "Middleware", "MiddlewareOption", "WithHeaderName", "WithUserIDFunc", "WithExposeHeader", "WithGlobalOnly", "WithOmitZeroUser"},
		},
		{
			packageName: "cacheepoch",
			document:    "cacheepoch/README.md",
			exports:     []string{"DefaultHeaderName", "Epochs", "FormatHeader", "FormatGlobalHeader", "ParseHeader", "ErrInvalidHeader", "Store", "MemoryStore", "NewMemoryStore", "Service", "NewService", "WithTTL", "WithMaxEntries", "WithClock", "WithReadTimeout", "WithOnError", "Middleware", "MiddlewareOption", "WithHeaderName", "WithUserIDFunc", "WithExposeHeader", "WithGlobalOnly", "WithOmitZeroUser"},
		},
		{
			packageName: "admintoken",
			document:    "README.md",
			exports:     []string{"Codec", "NewCodec", "Claims", "MaxAllowedClockSkew", "WithPreviousSecrets", "WithClock", "WithMaxClockSkew", "WithIssuer", "WithAudience", "WithPrefix", "WithDomain", "WithDefaultTTL", "EncodeEnvHash", "DecodeEnvHash", "VerifyPassword", "VerifyBcrypt", "VerifyCredentialBcrypt", "VerifySHA256Hex"},
		},
		{
			packageName: "admintoken",
			document:    "admintoken/README.md",
			exports:     []string{"Codec", "NewCodec", "Claims", "MaxAllowedClockSkew", "WithPreviousSecrets", "WithClock", "WithMaxClockSkew", "WithIssuer", "WithAudience", "WithPrefix", "WithDomain", "WithDefaultTTL", "EncodeEnvHash", "DecodeEnvHash", "VerifyPassword", "VerifyBcrypt", "VerifyCredentialBcrypt", "VerifySHA256Hex"},
		},
		{
			packageName: "forwardauth",
			document:    "README.md",
			exports:     []string{"Handler", "NewHandler", "Config", "CookieConfig", "DefaultCookieConfig", "HeaderConfig", "DefaultHeaderConfig", "Session", "RevocationChecker", "SanitizeReturnURI", "MaxAllowedClockSkew"},
		},
		{
			packageName: "forwardauth",
			document:    "forwardauth/README.md",
			exports:     []string{"Handler", "NewHandler", "Config", "CookieConfig", "DefaultCookieConfig", "Session", "RevocationChecker", "SanitizeReturnURI", "MaxAllowedClockSkew"},
		},
		{
			packageName: "phoneutil",
			document:    "README.md",
			exports:     []string{"MinDigits", "MaxDigits", "MinCountryCodeDigits", "MaxCountryCodeDigits", "DefaultVisibleSuffix", "ErrEmptyPhone", "ErrInvalidPhone", "ErrInvalidCountryCode", "NormalizeE164", "IsValidE164", "StripPlus", "Mask", "MaskPreserveLast", "SplitCountryCode"},
		},
		{
			packageName: "phoneutil",
			document:    "phoneutil/README.md",
			exports:     []string{"MinDigits", "MaxDigits", "DefaultVisibleSuffix", "NormalizeE164", "IsValidE164", "StripPlus", "Mask", "MaskPreserveLast", "SplitCountryCode"},
		},
		{
			packageName: "telemetry/otlp",
			document:    "telemetry/otlp/README.md",
			exports:     []string{"ErrInvalidConfig", "Option", "Provider", "New", "Init", "WithServiceName", "WithServiceVersion", "WithEnvironment", "WithResourceAttributes", "WithEndpoint", "WithInsecure", "WithHeaders", "WithTimeout", "WithCompression", "WithGzip", "WithTLSConfig", "WithHTTPClient", "WithPropagator", "WithSampler", "WithMetricInterval", "WithEnvLookup", "WithSpanExporter", "WithMetricReader", "DefaultLogBatchSize", "DefaultLogFlushInterval", "DefaultLogQueueSize", "DefaultLogMaxPayloadBytes", "DefaultLogMaxRetries", "DefaultLogMaxAttributes", "DefaultLogMaxAttributeDepth", "LogRecord", "LogOption", "LogExporter", "NewLogExporter", "WithLogEndpoint", "WithLogInsecure", "WithLogHeaders", "WithLogCompression", "WithLogGzip", "WithLogTimeout", "WithLogTLSConfig", "WithLogBatchSize", "WithLogFlushInterval", "WithLogQueueSize", "WithLogMaxPayloadBytes", "WithLogMaxRetries", "WithLogMaxAttributes", "WithLogMaxAttributeDepth", "WithLogRedactedKeys", "WithLogValueScrubber", "WithLogHTTPClient", "WithLogResourceAttributes", "WithLogServiceName", "WithLogServiceVersion", "WithLogEnvironment", "WithLogOnError", "WithLogEnvLookup", "SlogHandler", "NewSlogHandler"},
		},
	} {
		assertion := assertion
		t.Run(assertion.packageName, func(t *testing.T) {
			t.Parallel()
			document, err := os.ReadFile(assertion.document)
			if err != nil {
				t.Fatal(err)
			}
			exported := exportedNames(t, assertion.packageName)
			for _, name := range assertion.exports {
				if !strings.Contains(string(document), "`"+name+"`") && !strings.Contains(string(document), "`"+name+"(") && !strings.Contains(string(document), "`"+assertion.packageName+"."+name) {
					t.Errorf("%s must document %s.%s", assertion.document, assertion.packageName, name)
				}
				if !exported[name] {
					t.Errorf("%s documents missing export %s.%s", assertion.document, assertion.packageName, name)
				}
			}
		})
	}
}

func TestDocumentationDoesNotClaimRemovedUtilityAPIs(t *testing.T) {
	t.Parallel()

	removed := []struct {
		packageName string
		exportName  string
	}{
		{packageName: "sliceutil", exportName: "Map"},
		{packageName: "sliceutil", exportName: "Filter"},
		{packageName: "maputil", exportName: "Keys"},
		{packageName: "maputil", exportName: "Values"},
	}
	for _, path := range []string{
		"README.md",
		"AGENTS.md",
		"CHANGELOG.md",
		"BENCHMARKS.md",
		"CONTRIBUTING.md",
		"TESTING_PARAMETERS.md",
		"docs",
		"skills",
		"maputil",
		"sliceutil",
	} {
		for _, file := range markdownAndHTMLFiles(t, path) {
			contents, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, removedAPI := range removed {
				qualified := removedAPI.packageName + "." + removedAPI.exportName
				if strings.Contains(string(contents), qualified) {
					t.Errorf("%s claims removed API %s", file, qualified)
				}
			}
		}
	}
}

func exportedNames(t *testing.T, packageName string) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(packageName, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool)
	fset := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range parsed.Decls {
			switch declaration := declaration.(type) {
			case *ast.FuncDecl:
				if declaration.Recv == nil && ast.IsExported(declaration.Name.Name) {
					names[declaration.Name.Name] = true
				}
			case *ast.GenDecl:
				for _, spec := range declaration.Specs {
					switch spec := spec.(type) {
					case *ast.ValueSpec:
						for _, name := range spec.Names {
							if ast.IsExported(name.Name) {
								names[name.Name] = true
							}
						}
					case *ast.TypeSpec:
						if ast.IsExported(spec.Name.Name) {
							names[spec.Name.Name] = true
						}
					}
				}
			}
		}
	}
	return names
}

func markdownAndHTMLFiles(t *testing.T, path string) []string {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		return []string{path}
	}
	var files []string
	err = filepath.WalkDir(path, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || (!strings.HasSuffix(path, ".md") && !strings.HasSuffix(path, ".html")) {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
