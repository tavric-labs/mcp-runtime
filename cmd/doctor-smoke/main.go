package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"mcp-runtime/pkg/topology"
)

func main() {
	portNumber, err := parsePort(os.Getenv("PORT"))
	if err != nil {
		log.Fatal("doctor smoke server: PORT must be a valid TCP port")
	}
	handler := newHandler()
	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", portNumber),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	if err := server.ListenAndServe(); err != nil {
		log.Fatal(fmt.Errorf("doctor smoke server: %w", err))
	}
}

// parsePort resolves the listen port from the PORT value, defaulting to the
// standard MCP server port when it is empty.
func parsePort(port string) (int, error) {
	if port == "" {
		port = strconv.Itoa(topology.MCPServerPort)
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return 0, errors.New("PORT must be a valid TCP port")
	}
	return portNumber, nil
}

// newHandler answers 200 on every path, including /health and /ready.
func newHandler() http.Handler {
	handler := http.NewServeMux()
	handler.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	handler.HandleFunc("/ready", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	handler.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return handler
}
