package mypage

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// 本番で公開したことのある、現在より前のプライバシーポリシーの版。版を上げたら、上げる前の版をここに足す。
var publishedRetiredPrivacyVersions = []string{"v1", "v2", "v3"}

// 公開中の版を使い、過去の版に同意したアカウントだけが再同意を求められ、現在の版に同意すれば使えることを固定する。
// 本番で公開した旧版（直前の版を含む）の同意がどれも通らなくなることを検査する。
func TestCurrentPolicyRequiresReconsentOnlyForOlderConsent(t *testing.T) {
	current := CurrentPolicy()
	type testCase struct {
		name    string
		consent Policy
		want    string
	}
	cases := []testCase{
		{"older terms only", Policy{Privacy: current.Privacy, Terms: "v0"}, "PRIVACY_RECONSENT_REQUIRED"},
		{"current policy", current, ""},
	}
	for _, retired := range publishedRetiredPrivacyVersions {
		cases = append(cases, testCase{"published privacy policy " + retired, Policy{Privacy: retired, Terms: current.Terms}, "PRIVACY_RECONSENT_REQUIRED"})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NotContains(t, publishedRetiredPrivacyVersions, current.Privacy, "retired privacy policy version must not be the current one")
			h, s, _, reads := boundaryFixture()
			h.Auth.Policy = current
			s.account.PrivacyPolicyVersion, s.account.TermsVersion = tc.consent.Privacy, tc.consent.Terms
			w := boundaryRequest(h, "GET", "/api/mypage", "")
			if tc.want == "" {
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				require.Equal(t, 1, *reads)
				return
			}
			require.Equal(t, http.StatusForbidden, w.Code)
			require.Equal(t, tc.want, responseCode(t, w))
			require.Zero(t, *reads, "private data must not be read before reconsent")
		})
	}
}

// 画面が古い版のまま同意を送っても、サーバーは同意として記録せずに拒否する。
func TestStartRejectsConsentToRetiredPolicyVersion(t *testing.T) {
	current := CurrentPolicy()
	cases := []struct{ name, privacy, terms string }{
		{"older terms", current.Privacy, "v0"},
	}
	for _, retired := range publishedRetiredPrivacyVersions {
		cases = append(cases, struct{ name, privacy, terms string }{"published privacy policy " + retired, retired, current.Terms})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _, _, _ := boundaryFixture()
			h.Auth.Policy = current
			body := `{"privacyPolicyVersion":"` + tc.privacy + `","privacyAccepted":true,"termsVersion":"` + tc.terms + `","termsAccepted":true}`
			w := boundaryRequest(h, "POST", "/api/auth/youtube/start", body)
			require.Equal(t, "POLICY_VERSION_OUTDATED", responseCode(t, w), w.Body.String())
		})
	}
}
