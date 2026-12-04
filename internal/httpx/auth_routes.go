package httpx

import (
	"errors"
	"net/http"
	"time"

	"marigold/internal/auth"
)

// codeRequest is the body of POST /v1/auth/code.
type codeRequest struct {
	Contact string `json:"contact"`
}

// verifyRequest is the body of POST /v1/auth/verify.
type verifyRequest struct {
	Contact string `json:"contact"`
	Code    string `json:"code"`
}

// verifyResponse is the body of a successful verification. The token is not in
// it: it travels in the Set-Cookie header only.
type verifyResponse struct {
	UserID    string `json:"user_id"`
	ExpiresAt string `json:"expires_at"` // RFC 3339
}

// RegisterAuth registers the sign-in routes on s, served by svc:
// POST /v1/auth/code {contact} answers 202, the same for a known and an unknown
// contact; POST /v1/auth/verify {contact, code} answers 200 and sets the session
// cookie; POST /v1/auth/logout answers 204, clears the cookie and revokes the
// session. Errors are problems with the codes of the phase-03 contract.
func RegisterAuth(s *Server, svc *auth.Service) {
	s.HandleFunc("POST /v1/auth/code", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		in, err := ReadJSON[codeRequest](w, r, s.cfg.MaxBodyBytes)
		if err != nil {
			return
		}
		switch err := svc.RequestCode(r.Context(), in.Contact); {
		case err == nil:
			WriteJSON(w, http.StatusAccepted, statusBody{Status: "sent"})
		case errors.Is(err, auth.ErrInvalidContact):
			Error(w, r, http.StatusBadRequest, "invalid_contact", "the contact must be an email address or a phone number with its country code")
		case errors.Is(err, auth.ErrDelivery):
			// What the sender reports is its own and may name the contact:
			// only the fact that delivery failed is logged here.
			s.authFailed(r, auth.ErrDelivery)
			Error(w, r, http.StatusServiceUnavailable, "delivery_failed", "the code could not be delivered")
		default:
			s.authFailed(r, err)
			Error(w, r, http.StatusInternalServerError, "internal", "the code request failed")
		}
	})

	s.HandleFunc("POST /v1/auth/verify", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		in, err := ReadJSON[verifyRequest](w, r, s.cfg.MaxBodyBytes)
		if err != nil {
			return
		}
		token, sess, err := svc.VerifyCode(r.Context(), in.Contact, in.Code)
		switch {
		case err == nil:
			auth.SetCookie(w, token, sess.ExpiresAt, s.cfg.SecureCookies)
			WriteJSON(w, http.StatusOK, verifyResponse{
				UserID:    sess.UserID.String(),
				ExpiresAt: sess.ExpiresAt.UTC().Format(time.RFC3339),
			})
		case errors.Is(err, auth.ErrInvalidContact):
			Error(w, r, http.StatusBadRequest, "invalid_contact", "the contact must be an email address or a phone number with its country code")
		case errors.Is(err, auth.ErrInvalidCode):
			Error(w, r, http.StatusUnauthorized, "invalid_code", "the code is not valid")
		case errors.Is(err, auth.ErrCodeExpired):
			Error(w, r, http.StatusUnauthorized, "code_expired", "the code has expired")
		case errors.Is(err, auth.ErrTooManyAttempts):
			Error(w, r, http.StatusTooManyRequests, "too_many_attempts", "too many wrong codes: request a new code")
		default:
			s.authFailed(r, err)
			Error(w, r, http.StatusInternalServerError, "internal", "the verification failed")
		}
	})

	s.HandleFunc("POST /v1/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var err error
		if token := auth.TokenFromRequest(r); token != "" {
			err = svc.Revoke(r.Context(), token)
		}
		// The browser forgets the cookie whether or not the session could be revoked.
		auth.ClearCookie(w, s.cfg.SecureCookies)
		if err != nil {
			s.authFailed(r, err)
			Error(w, r, http.StatusInternalServerError, "internal", "the session could not be revoked")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
