package mypage

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// 公開中の版を使い、過去の版に同意したアカウントだけが再同意を求められ、現在の版に同意すれば使えることを固定する。
// 版を上げるたびに旧版（"v1"）の同意が通らなくなる契約は、定数の値ではなく「現在の版と違う」ことで検査する。
func TestCurrentPolicyRequiresReconsentOnlyForOlderConsent(t *testing.T) {
	current := CurrentPolicy()
	for _, tc := range []struct {
		name    string
		consent Policy
		want    string
	}{
		{"older privacy policy only", Policy{Privacy: "v1", Terms: current.Terms}, "PRIVACY_RECONSENT_REQUIRED"},
		{"older terms only", Policy{Privacy: current.Privacy, Terms: "v0"}, "PRIVACY_RECONSENT_REQUIRED"},
		{"current policy", current, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NotEqual(t, "v1", current.Privacy, "retired privacy policy version must not be the current one")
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
	for _, tc := range []struct{ name, privacy, terms string }{
		{"older privacy policy", "v1", current.Terms},
		{"older terms", current.Privacy, "v0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, _, _ := boundaryFixture()
			h.Auth.Policy = current
			body := `{"privacyPolicyVersion":"` + tc.privacy + `","privacyAccepted":true,"termsVersion":"` + tc.terms + `","termsAccepted":true}`
			w := boundaryRequest(h, "POST", "/api/auth/youtube/start", body)
			require.Equal(t, "POLICY_VERSION_OUTDATED", responseCode(t, w), w.Body.String())
		})
	}
}
