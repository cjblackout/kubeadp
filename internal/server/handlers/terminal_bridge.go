// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// sessionBridgeOptions configures the shared WebSocket bridge between a
// browser/CLI client and an orchestrator's /api/v1/sessions/{name}/attach
// endpoint.
type sessionBridgeOptions struct {
	AgentURL        string
	SessionName     string
	Mode            string
	Token           string
	Caller          string
	Upgrader        *websocket.Upgrader
	DialErrJSON     bool // true for dashboard API (writeError), false for public share (http.Error)
	ReadOnlyFilter  bool // drop non-resize client frames in bridge
	RevalidateEvery time.Duration
	Revalidate      func(ctx context.Context) (bool, string)
	OnUpgradeError  func(err error)
	OnConnected     func()
}

// dialAndBridgeSessionTerminal dials the orchestrator attach WebSocket,
// upgrades the client connection, and pumps frames bidirectionally until
// either peer closes or Revalidate rejects the connection.
func dialAndBridgeSessionTerminal(w http.ResponseWriter, r *http.Request, opts sessionBridgeOptions) {
	wsURL := strings.TrimRight(strings.Replace(opts.AgentURL, "http://", "ws://", 1), "/") +
		"/api/v1/sessions/" + url.PathEscape(opts.SessionName) + "/attach?mode=" + url.QueryEscape(opts.Mode)
	hdr := http.Header{}
	if opts.Token != "" {
		hdr.Set("Authorization", "Bearer "+opts.Token)
	}
	if opts.Caller != "" {
		hdr.Set("X-Kubeadp-Caller", opts.Caller)
	}

	daemonConn, resp, err := websocket.DefaultDialer.DialContext(r.Context(), wsURL, hdr)
	if err != nil {
		if resp != nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
			_ = resp.Body.Close()
			daemonErrorPassthrough(w, resp.StatusCode, body)
			return
		}
		if opts.DialErrJSON {
			writeError(w, http.StatusBadGateway, "Failed to connect to orchestrator", err.Error())
		} else {
			http.Error(w, "Failed to connect to orchestrator", http.StatusBadGateway)
		}
		return
	}
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	defer func() { _ = daemonConn.Close() }()

	ws, err := opts.Upgrader.Upgrade(w, r, nil)
	if err != nil {
		if opts.OnUpgradeError != nil {
			opts.OnUpgradeError(err)
		}
		return
	}
	defer func() { _ = ws.Close() }()

	ws.SetReadLimit(sessionTerminalFrameLimit)
	daemonConn.SetReadLimit(sessionTerminalFrameLimit)
	if opts.OnConnected != nil {
		opts.OnConnected()
	}

	var (
		wg        sync.WaitGroup
		wsMu      sync.Mutex
		daemonMu  sync.Mutex
		stopReval context.CancelFunc
	)
	if opts.Revalidate != nil && opts.RevalidateEvery > 0 {
		var revalCtx context.Context
		revalCtx, stopReval = context.WithCancel(context.WithoutCancel(r.Context()))
		defer stopReval()
		go func() {
			ticker := time.NewTicker(opts.RevalidateEvery)
			defer ticker.Stop()
			for {
				select {
				case <-revalCtx.Done():
					return
				case <-ticker.C:
					if ok, msg := opts.Revalidate(revalCtx); !ok {
						wsMu.Lock()
						_ = ws.WriteMessage(websocket.CloseMessage,
							websocket.FormatCloseMessage(websocket.ClosePolicyViolation, msg))
						wsMu.Unlock()
						_ = ws.Close()
						_ = daemonConn.Close()
						return
					}
				}
			}
		}()
	}

	pump := func(src, dst *websocket.Conn, dstMu *sync.Mutex, filterRO bool) {
		defer wg.Done()
		defer func() {
			if stopReval != nil {
				stopReval()
			}
		}()
		for {
			msgType, data, err := src.ReadMessage()
			if err != nil {
				if opts.DialErrJSON {
					var cErr *websocket.CloseError
					if errors.As(err, &cErr) {
						if cErr.Code != websocket.CloseNormalClosure &&
							cErr.Code != websocket.CloseInternalServerErr {
							cErr.Code = websocket.CloseInternalServerErr
						}
						dstMu.Lock()
						_ = dst.WriteControl(websocket.CloseMessage,
							websocket.FormatCloseMessage(cErr.Code, cErr.Text),
							time.Now().Add(2*time.Second))
						dstMu.Unlock()
					}
				}
				_ = dst.Close()
				return
			}
			if filterRO && !isAllowedReadOnlyControlFrame(msgType, data) {
				continue
			}
			dstMu.Lock()
			werr := dst.WriteMessage(msgType, data)
			dstMu.Unlock()
			if werr != nil {
				_ = src.Close()
				return
			}
		}
	}

	wg.Add(2)
	go pump(ws, daemonConn, &daemonMu, opts.ReadOnlyFilter)
	go pump(daemonConn, ws, &wsMu, false)
	wg.Wait()
}

// daemonErrorPassthrough forwards a pre-upgrade daemon error to the
// dashboard caller: JSON bodies keep their status and shape, anything else
// becomes a standard error response.
func daemonErrorPassthrough(w http.ResponseWriter, status int, body []byte) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(trimmed)
		return
	}
	msg := string(trimmed)
	if msg == "" {
		msg = http.StatusText(status)
	}
	writeError(w, status, "OrchestratorError", msg)
}
