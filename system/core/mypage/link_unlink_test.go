package mypage

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

const unlinkPath = "/api/auth/unlink"

type fakeLinkRemover struct {
	bindings []LoginBinding
	err      error
}

func (f *fakeLinkRemover) Unlink(_ context.Context, binding LoginBinding, checkpoint string) error {
	if checkpoint == "" {
		return errors.New("missing access checkpoint")
	}
	f.bindings = append(f.bindings, binding)
	return f.err
}

type fixedMaintenance struct{ err error }

func (m fixedMaintenance) Check(context.Context) error { return m.err }
func (m fixedMaintenance) PublicStatus(context.Context) (MaintenanceStatus, error) {
	return MaintenanceStatus{}, m.err
}

func TestUnlinkRequiresEveryLoginBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		status           int
		setup            func(*HTTPHandler, *boundaryVerifier)
	}{
		{"App Check", "", "APP_CHECK_REQUIRED", 403, func(_ *HTTPHandler, v *boundaryVerifier) { v.appErr = errors.New("private detail") }},
		{"ID token", "", "AUTH_REQUIRED", 401, func(_ *HTTPHandler, v *boundaryVerifier) { v.tokenErr = errors.New("private detail") }},
		{"provider", "", "AUTH_REQUIRED", 401, func(_ *HTTPHandler, v *boundaryVerifier) { v.identity.Provider = "google.com" }},
		{"generation claim", "", "AUTH_REQUIRED", 401, func(_ *HTTPHandler, v *boundaryVerifier) { v.identity.LinkGeneration = "" }},
		{"maintenance", "", "MAINTENANCE_ACTIVE", 503, func(h *HTTPHandler, _ *boundaryVerifier) {
			h.Maintenance = fixedMaintenance{apiError("MAINTENANCE_ACTIVE")}
		}},
		{"restriction", "", "SERVICE_ACCESS_RESTRICTED", 403, func(h *HTTPHandler, _ *boundaryVerifier) {
			h.Auth.Access = restrictedAccess(h.Auth.Now(), false)
		}},
		{"deletion", "", "DATA_DELETION_IN_PROGRESS", 403, func(h *HTTPHandler, _ *boundaryVerifier) {
			h.Auth.Access = restrictedAccess(h.Auth.Now(), true)
		}},
		{"origin", "", "INVALID_REQUEST", 400, func(*HTTPHandler, *boundaryVerifier) {}},
		{"body", `{"uid":"someone-else"}`, "INVALID_REQUEST", 400, func(*HTTPHandler, *boundaryVerifier) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, v, _ := boundaryFixture()
			links := &fakeLinkRemover{}
			h.Links = links
			tc.setup(h, v)
			r := newBoundaryRequest(h, "POST", unlinkPath, tc.body)
			if tc.name == "origin" {
				r.Header.Set("Origin", "https://other.example.test")
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, tc.want, responseCode(t, w))
			require.Empty(t, links.bindings)
		})
	}
}

func TestUnlinkUsesOnlyTheVerifiedLoginAndSkipsUseAndConsent(t *testing.T) {
	h, store, v, _ := boundaryFixture()
	links := &fakeLinkRemover{}
	h.Links = links
	store.account.PrivacyPolicyVersion = "older"
	w := boundaryRequest(h, "POST", unlinkPath, "")
	require.Equal(t, 204, w.Code)
	require.Empty(t, w.Body.String())
	require.Equal(t, []LoginBinding{v.identity.LoginBinding}, links.bindings)
	require.Zero(t, store.uses, "解除の操作を、使った記録として書き戻さない")
}

func TestUnlinkReportsFailureWithoutDependencyDetail(t *testing.T) {
	for want, err := range map[string]error{
		"TEMPORARY_UNAVAILABLE": errors.New("private dependency detail"),
		"WEB_ACCOUNT_REQUIRED":  fmt.Errorf("commit link removal: %w", apiError("WEB_ACCOUNT_REQUIRED")),
		"AUTH_REQUIRED":         apiError("AUTH_REQUIRED"),
	} {
		h, _, _, _ := boundaryFixture()
		h.Links = &fakeLinkRemover{err: err}
		w := boundaryRequest(h, "POST", unlinkPath, "")
		require.Equal(t, statusFor(want), w.Code)
		require.Equal(t, want, responseCode(t, w))
		require.NotContains(t, w.Body.String(), "private")
	}
}
