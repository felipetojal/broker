package auth

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"mime"
	"net/http"
	"strings"
	"time"
)

const (
	requestTimeout = 10 * time.Second
	maxBodyBytes   = 4096
)

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// RegisterRoutes publica as rotas de autenticação. onLogout encerra as conexões em
// tempo real da sessão revogada.
func (s *Service) RegisterRoutes(mux *http.ServeMux, onLogout func(sessionID string)) {
	mux.HandleFunc("/register", s.handleRegister)
	mux.HandleFunc("/login", s.handleLogin)
	mux.HandleFunc("/logout", s.handleLogout(onLogout))
	mux.HandleFunc("/session", s.handleSession)
}

func (s *Service) handleRegister(w http.ResponseWriter, r *http.Request) {
	c, ok := readCredentials(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	err := s.Register(ctx, c.Username, c.Password)
	switch {
	case err == nil:
		writeJSON(w, http.StatusCreated, map[string]string{"user_id": c.Username})
	case errors.Is(err, ErrInvalidUsername), errors.Is(err, ErrPasswordLength):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrUserExists):
		writeError(w, http.StatusConflict, err.Error())
	default:
		internalError(w, "cadastro", err)
	}
}

func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request) {
	c, ok := readCredentials(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	token, session, err := s.Login(ctx, c.Username, c.Password)
	switch {
	case err == nil:
		log.Printf("auth: login user=%s", session.UserID)
		writeJSON(w, http.StatusOK, map[string]any{
			"token": token, "user_id": session.UserID, "expires_at": session.ExpiresAt})
	case errors.Is(err, ErrInvalidCredentials):
		log.Printf("auth: login recusado de %s", r.RemoteAddr)
		writeError(w, http.StatusUnauthorized, err.Error())
	default:
		internalError(w, "login", err)
	}
}

func (s *Service) handleLogout(onLogout func(string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !allowMethod(w, r, http.MethodPost) {
			return
		}
		session, ok := s.fromBearer(w, r)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		defer cancel()
		if err := s.Logout(ctx, session); err != nil {
			internalError(w, "logout", err)
			return
		}
		if onLogout != nil {
			onLogout(session.ID)
		}
		log.Printf("auth: logout user=%s", session.UserID)
		w.WriteHeader(http.StatusNoContent)
	}
}

// handleSession devolve o estado do próprio investidor, usado após reconexão.
func (s *Service) handleSession(w http.ResponseWriter, r *http.Request) {
	if !allowMethod(w, r, http.MethodGet) {
		return
	}
	session, ok := s.fromBearer(w, r)
	if !ok {
		return
	}
	state, err := s.State(session)
	if err != nil {
		internalError(w, "estado da sessão", err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Service) fromBearer(w http.ResponseWriter, r *http.Request) (Session, bool) {
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found {
		writeError(w, http.StatusUnauthorized, ErrInvalidToken.Error())
		return Session{}, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	session, err := s.Authenticate(ctx, token)
	if errors.Is(err, ErrInvalidToken) {
		writeError(w, http.StatusUnauthorized, err.Error())
		return Session{}, false
	}
	if err != nil {
		internalError(w, "autenticação", err)
		return Session{}, false
	}
	return session, true
}

func allowMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	writeError(w, http.StatusMethodNotAllowed, "método não permitido")
	return false
}

// readCredentials aceita somente POST com JSON: a senha nunca vai na URL.
func readCredentials(w http.ResponseWriter, r *http.Request) (credentials, bool) {
	var c credentials
	if !allowMethod(w, r, http.MethodPost) {
		return c, false
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "envie application/json")
		return c, false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&c); err != nil {
		writeError(w, http.StatusBadRequest, "JSON inválido")
		return c, false
	}
	return c, true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func internalError(w http.ResponseWriter, operation string, err error) {
	log.Printf("auth: falha em %s: %v", operation, err)
	writeError(w, http.StatusInternalServerError, "falha interna; tente novamente")
}
