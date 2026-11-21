package auth

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"ilapor/backend/internal/platform/httpx"
)

const maxAuthBodyBytes = 16 * 1024 // 16 KB limit for JSON auth payloads

// Handler serves /api/v1/auth/* endpoints.
type Handler struct {
	svc          *Service
	logger       *slog.Logger
	cookieSecure bool
	loginLimiter *LoginRateLimiter
}

// NewHandler creates a new HTTP handler for authentication routes.
func NewHandler(svc *Service, logger *slog.Logger, cookieSecure bool, loginLimiter *LoginRateLimiter) *Handler {
	return &Handler{
		svc:          svc,
		logger:       logger,
		cookieSecure: cookieSecure,
		loginLimiter: loginLimiter,
	}
}

// RegisterRoutes mounts the /api/v1/auth/* endpoints onto mux.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/auth/register", h.handleRegister)

	var loginHandler http.Handler = http.HandlerFunc(h.handleLogin)
	if h.loginLimiter != nil {
		loginHandler = h.loginLimiter.Middleware(loginHandler)
	}
	mux.Handle("POST /api/v1/auth/login", loginHandler)

	mux.Handle("POST /api/v1/auth/logout", RequireAuth(h.svc, http.HandlerFunc(h.handleLogout)))
	mux.Handle("GET /api/v1/auth/me", RequireAuth(h.svc, http.HandlerFunc(h.handleMe)))
}

type registerRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	FullName string `json:"full_name"`
}

func (h *Handler) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Format JSON request tidak valid.", nil)
		return
	}

	user, err := h.svc.RegisterReporter(r.Context(), RegisterInput{
		Email:    req.Email,
		Password: req.Password,
		FullName: req.FullName,
	})
	if err != nil {
		var valErr *ValidationError
		if errors.As(err, &valErr) {
			httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Input registrasi tidak valid.", valErr.Fields)
			return
		}
		if errors.Is(err, ErrEmailTaken) {
			httpx.WriteError(w, r, http.StatusConflict, "EMAIL_TAKEN", "Email sudah terdaftar.", nil)
			return
		}
		h.logger.ErrorContext(r.Context(), "register reporter failed",
			slog.String("request_id", httpx.RequestID(r.Context())),
			slog.String("error", err.Error()),
		)
		httpx.WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Gagal memproses registrasi.", nil)
		return
	}

	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"data": map[string]any{
			"user": user,
		},
	})
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Format JSON request tidak valid.", nil)
		return
	}

	clientIP := ClientIP(r)
	if h.loginLimiter != nil && h.loginLimiter.TrustedProxies() != nil {
		clientIP = h.loginLimiter.TrustedProxies().ClientIP(r)
	}

	rawToken, expiresAt, user, err := h.svc.Login(
		r.Context(),
		req.Email,
		req.Password,
		r.UserAgent(),
		clientIP,
	)
	if err != nil {
		if errors.Is(err, ErrInvalidCredentials) {
			httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Email atau password tidak valid.", nil)
			return
		}
		if errors.Is(err, ErrUserInactive) {
			httpx.WriteError(w, r, http.StatusForbidden, "FORBIDDEN", "Akun pengguna tidak aktif.", nil)
			return
		}
		h.logger.ErrorContext(r.Context(), "login failed due to internal error",
			slog.String("request_id", httpx.RequestID(r.Context())),
			slog.String("error", err.Error()),
		)
		httpx.WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Gagal memproses login.", nil)
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		Expires:  expiresAt,
		MaxAge:   int(h.svc.SessionTTL().Seconds()),
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"user": user,
		},
	})
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(SessionCookieName); err == nil && cookie.Value != "" {
		if err := h.svc.Logout(r.Context(), cookie.Value); err != nil {
			h.logger.ErrorContext(r.Context(), "logout session deletion failed",
				slog.String("request_id", httpx.RequestID(r.Context())),
				slog.String("error", err.Error()),
			)
			httpx.WriteError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Gagal mencabut sesi login.", nil)
			return
		}
	}

	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0).UTC(),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"status": "logged_out",
		},
	})
}

func (h *Handler) handleMe(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"user": user,
		},
	})
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}
