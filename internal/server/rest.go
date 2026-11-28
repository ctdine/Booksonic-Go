package server

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"

	"github.com/ctdine/Booksonic-Go/internal/auth"
)

type RESTHandler struct {
	authenticator *auth.Authenticator
	logger        *log.Logger
}

type responseEnvelope struct {
	Response apiResponse `json:"subsonic-response" xml:"subsonic-response"`
}

type apiResponse struct {
	XMLName       xml.Name  `json:"-" xml:"subsonic-response"`
	Status        string    `json:"status" xml:"status,attr"`
	Version       string    `json:"version" xml:"version,attr"`
	Type          string    `json:"type" xml:"type,attr"`
	ServerVersion string    `json:"serverVersion" xml:"serverVersion,attr"`
	Error         *apiError `json:"error,omitempty" xml:"error,omitempty"`
}

type apiError struct {
	Code    int    `json:"code" xml:"code,attr"`
	Message string `json:"message" xml:"message,attr"`
}

func NewRESTHandler(authenticator *auth.Authenticator, logger *log.Logger) (*RESTHandler, error) {
	if authenticator == nil {
		return nil, errors.New("authenticator is required")
	}
	if logger == nil {
		logger = log.Default()
	}
	return &RESTHandler{authenticator: authenticator, logger: logger}, nil
}

func (h *RESTHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix(r.URL.Path, ".view")
	if path != "/rest/ping" && !strings.HasSuffix(path, "/rest/ping") {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	format := r.URL.Query().Get("f")
	if format == "" {
		format = "xml"
	}
	if format != "xml" && format != "json" {
		http.Error(w, "unsupported response format", http.StatusBadRequest)
		return
	}

	query := r.URL.Query()
	_, err := h.authenticator.Authenticate(r.Context(), clientAddress(r.RemoteAddr), query.Get("u"), auth.Login{
		Password: query.Get("p"),
		Token:    query.Get("t"),
		Salt:     query.Get("s"),
	})
	switch {
	case err == nil:
		h.writeResponse(w, format, apiResponse{Status: "ok"})
	case errors.Is(err, auth.ErrInvalidCredentials):
		h.writeResponse(w, format, apiResponse{
			Status: "failed",
			Error:  &apiError{Code: 40, Message: "Wrong username or password"},
		})
	case errors.Is(err, auth.ErrRateLimited):
		h.writeResponse(w, format, apiResponse{
			Status: "failed",
			Error:  &apiError{Code: 40, Message: "Too many failed login attempts"},
		})
	default:
		h.logger.Printf("authenticate Subsonic request: %v", err)
		http.Error(w, "authentication service unavailable", http.StatusInternalServerError)
	}
}

func clientAddress(remoteAddress string) string {
	host, _, err := net.SplitHostPort(remoteAddress)
	if err == nil {
		return host
	}
	return remoteAddress
}

func (h *RESTHandler) writeResponse(w http.ResponseWriter, format string, response apiResponse) {
	response.Version = "1.15.0"
	response.Type = "booksonic-go"
	response.ServerVersion = "0.1.0"
	w.Header().Set("Content-Type", "application/"+format+"; charset=utf-8")
	w.WriteHeader(http.StatusOK)

	envelope := responseEnvelope{Response: response}
	var err error
	if format == "json" {
		err = json.NewEncoder(w).Encode(envelope)
	} else {
		_, _ = fmt.Fprint(w, xml.Header)
		err = xml.NewEncoder(w).Encode(response)
	}
	if err != nil {
		h.logger.Printf("write Subsonic response: %v", err)
	}
}
