package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

const (
	Invalid      = 40001
	Unauthorized = 40101
	Forbidden    = 40301
	Missing      = 40401
	Expired      = 41001
	Limited      = 42901
	Internal     = 50001
	Upstream     = 50201
)

type envelope struct {
	Code      int    `json:"code"`
	Message   string `json:"message"`
	Data      any    `json:"data"`
	RequestID string `json:"request_id"`
}

func Success(c *gin.Context, status int, data any) {
	c.JSON(status, envelope{Message: "ok", Data: data, RequestID: c.GetString("request_id")})
}

func Failure(c *gin.Context, status, code int, message string) {
	c.JSON(status, envelope{Code: code, Message: message, RequestID: c.GetString("request_id")})
}

// fileResponse keeps ServeContent errors in the API envelope while streaming
// successful file responses directly to the client.
type fileResponse struct {
	http.ResponseWriter
	errorStatus int
}

func (w *fileResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *fileResponse) WriteHeader(status int) {
	if status >= 400 {
		w.errorStatus = status
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *fileResponse) Write(p []byte) (int, error) {
	if w.errorStatus != 0 {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}

func (w *fileResponse) finish(c *gin.Context) {
	if w.errorStatus == 0 {
		return
	}
	for _, key := range []string{"Content-Disposition", "Content-Type", "Content-Length", "Content-Encoding"} {
		w.Header().Del(key)
	}
	code := Invalid
	if w.errorStatus >= 500 {
		code = Internal
	}
	Failure(c, w.errorStatus, code, http.StatusText(w.errorStatus))
}
