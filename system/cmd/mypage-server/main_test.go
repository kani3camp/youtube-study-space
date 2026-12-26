package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"app.modules/core/mypage"
)

func TestBootstrapRequiresExplicitReadinessAndRejectsUnsafeConfigurationWithoutADC(t *testing.T) {
	values := syntheticConfiguration()
	get := func(key string) string { return values[key] }
	config, err := configurationFrom(get)
	require.NoError(t, err)
	require.Equal(t, "8080", config.port)
	values["MYPAGE_HOSTING_BACKEND_HOST"] = "mypage-api-observed-et.a.run.app"
	config, err = configurationFrom(get)
	require.NoError(t, err)
	require.Equal(t, values["MYPAGE_HOSTING_BACKEND_HOST"], config.server.HostingBackendHost)
	for _, tc := range []struct{ key, value string }{{"MYPAGE_INFRASTRUCTURE_READY", ""}, {"FIRESTORE_EMULATOR_HOST", "127.0.0.1:8080"}, {"FIREBASE_AUTH_EMULATOR_HOST", "127.0.0.1:9099"}, {"GOOGLE_APPLICATION_CREDENTIALS", "synthetic-key-file"}, {"MYPAGE_ENVIRONMENT", "unknown"}, {"MYPAGE_REGION", "asia-northeast2"}, {"MYPAGE_PUBLIC_ORIGIN", "http://example.invalid"}, {"MYPAGE_HOSTING_BACKEND_HOST", "other.example.test"}, {"MYPAGE_SIGNER_EMAIL", "synthetic@demo-other.iam.gserviceaccount.com"}, {"MYPAGE_OAUTH_CLIENT_SECRET", ""}, {"MYPAGE_WEB_APP_ID", "1:987654321:web:synthetic"}, {"PORT", "synthetic"}, {"PORT", "65536"}, {"GOOGLE_CLOUD_PROJECT", "invalid project"}} {
		t.Run(tc.key, func(t *testing.T) {
			old := values[tc.key]
			values[tc.key] = tc.value
			defer func() { values[tc.key] = old }()
			_, err := configurationFrom(get)
			require.Equal(t, "MyPage configuration unavailable", err.Error())
		})
	}
}

func TestConfigurationUsesSourcePolicyVersionsAndIgnoresRetiredEnvironment(t *testing.T) {
	values := syntheticConfiguration()
	// 旧Cloud Runに残る値は読まない。同意版はソースの定数だけで決める。
	values["MYPAGE_PRIVACY_VERSION"] = "retired-synthetic-p"
	values["MYPAGE_TERMS_VERSION"] = "retired-synthetic-t"
	config, err := configurationFrom(func(key string) string { return values[key] })
	require.NoError(t, err)
	require.Equal(t, mypage.Policy{Privacy: mypage.CurrentPrivacyPolicyVersion, Terms: mypage.CurrentTermsVersion}, config.server.Policy)
}

func TestProductionMonthlyHistoryIsOffUnlessExplicitlyEnabled(t *testing.T) {
	values := syntheticConfiguration()
	values["MYPAGE_ENVIRONMENT"], values["MYPAGE_REGION"] = "production", "asia-northeast2"
	for value, want := range map[string]bool{"": false, "false": false, "1": false, "TRUE": false, "true": true} {
		values["MYPAGE_MONTHLY_HISTORY_ENABLED"] = value
		config, err := configurationFrom(func(key string) string { return values[key] })
		require.NoError(t, err)
		require.Equal(t, want, config.server.MonthlyHistory, value)
	}
}

func TestDevelopmentMonthlyHistoryNeedsNoConfiguration(t *testing.T) {
	values := syntheticConfiguration()
	config, err := configurationFrom(func(key string) string { return values[key] })
	require.NoError(t, err)
	require.True(t, config.server.MonthlyHistory)
}

func syntheticConfiguration() map[string]string {
	return map[string]string{"MYPAGE_INFRASTRUCTURE_READY": "true", "MYPAGE_ENVIRONMENT": "development", "MYPAGE_REGION": "asia-southeast2", "GOOGLE_CLOUD_PROJECT": "demo-mypage", "MYPAGE_PROJECT_NUMBER": "123456789", "MYPAGE_WEB_APP_ID": "1:123456789:web:synthetic", "MYPAGE_PUBLIC_ORIGIN": "https://example.invalid", "MYPAGE_SIGNER_EMAIL": "mypage-signer@demo-mypage.iam.gserviceaccount.com", "MYPAGE_OAUTH_CLIENT_ID": "synthetic-client", "MYPAGE_OAUTH_CLIENT_SECRET": "synthetic-secret"}
}
