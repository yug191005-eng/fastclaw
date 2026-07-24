package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gorilla/websocket"

	"github.com/fastclaw-ai/fastclaw/internal/auth"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

// wsFrame is the envelope for all WebSocket messages.
type wsFrame struct {
	Type    string          `json:"type"`              // "req", "res", "event"
	ID      string          `json:"id,omitempty"`      // request/response correlation
	Event   string          `json:"event,omitempty"`   // for type=event
	Method  string          `json:"method,omitempty"`  // for type=req
	Params  json.RawMessage `json:"params,omitempty"`  // for type=req
	OK      *bool           `json:"ok,omitempty"`      // for type=res
	Payload json.RawMessage `json:"payload,omitempty"` // for type=res
	Error   *wsError        `json:"error,omitempty"`   // for type=res
}

type wsError struct {
	Message string `json:"message"`
}

type connectParams struct {
	Auth struct {
		Token string `json:"token"`
	} `json:"auth"`
}

// HandleWebSocket handles WebSocket connections for the OpenClaw protocol.
func (s *Server) HandleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Error("websocket upgrade failed", "error", err)
		return
	}
	defer conn.Close()

	slog.Info("websocket client connected", "remote", r.RemoteAddr)

	// Send connect challenge
	challenge := wsFrame{
		Type:  "event",
		Event: "connect.challenge",
	}
	if err := conn.WriteJSON(challenge); err != nil {
		slog.Error("websocket write challenge failed", "error", err)
		return
	}

	authenticated := false
	var wsIdent auth.Identity
	var wsToken string

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				slog.Info("websocket client disconnected", "remote", r.RemoteAddr)
			} else {
				slog.Error("websocket read error", "error", err)
			}
			return
		}

		var frame wsFrame
		if err := json.Unmarshal(raw, &frame); err != nil {
			slog.Warn("websocket invalid frame", "error", err)
			continue
		}

		if frame.Type != "req" {
			continue
		}

		switch frame.Method {
		case "connect":
			var params connectParams
			if err := json.Unmarshal(frame.Params, &params); err != nil {
				s.wsRespondError(conn, frame.ID, "invalid connect params")
				continue
			}

			ident, err := s.authResolver.ResolveBearer(r.Context(), params.Auth.Token)
			if err != nil {
				s.wsRespondError(conn, frame.ID, "authentication failed")
				continue
			}
			// Validate the handshake and retain the bearer token. Later request
			// frames re-resolve it so revocation and type=user Agent ownership
			// changes take effect without reconnecting.
			wsIdent = ident
			wsToken = params.Auth.Token
			authenticated = true
			s.wsRespondOK(conn, frame.ID, json.RawMessage(`{}`))

		case "agents.list":
			if !authenticated {
				s.wsRespondError(conn, frame.ID, "not authenticated")
				continue
			}

			// Re-resolve on every request frame. A type=user key automatically
			// gains its owner's newly created Agents, and another replica may
			// still hold a pre-create UserSpace cache; both facts can change
			// after the WebSocket connect handshake.
			space, freshIdent, err := s.resolveWebSocketAgentSpace(r.Context(), wsToken)
			if err != nil {
				authenticated = false
				s.wsRespondError(conn, frame.ID, "authentication or user space refresh failed")
				continue
			}
			wsIdent = freshIdent
			payload, _ := json.Marshal(map[string]any{"agents": buildAgentList(space, wsIdent)})
			s.wsRespondOK(conn, frame.ID, payload)

		default:
			s.wsRespondError(conn, frame.ID, "unknown method: "+frame.Method)
		}
	}
}

// resolveWebSocketAgentSpace performs the per-frame equivalent of HTTP auth
// middleware plus refreshAuthorizedAgents. Keeping it outside the connection
// loop makes the freshness contract directly testable.
func (s *Server) resolveWebSocketAgentSpace(ctx context.Context, token string) (*UserSpaceView, auth.Identity, error) {
	if s.authResolver == nil || s.resolver == nil {
		return nil, auth.Identity{}, errors.New("websocket auth not configured")
	}
	ident, err := s.authResolver.ResolveBearer(ctx, token)
	if err != nil {
		return nil, auth.Identity{}, err
	}
	space, err := s.resolver.UserSpaceFor(ident.UserID)
	if err != nil {
		return nil, auth.Identity{}, err
	}
	s.refreshAuthorizedAgents(ctx, space, ident)
	return space, ident, nil
}

func (s *Server) wsRespondOK(conn *websocket.Conn, id string, payload json.RawMessage) {
	ok := true
	resp := wsFrame{
		Type:    "res",
		ID:      id,
		OK:      &ok,
		Payload: payload,
	}
	if err := conn.WriteJSON(resp); err != nil {
		slog.Error("websocket write error", "error", err)
	}
}

func (s *Server) wsRespondError(conn *websocket.Conn, id string, msg string) {
	ok := false
	resp := wsFrame{
		Type:  "res",
		ID:    id,
		OK:    &ok,
		Error: &wsError{Message: msg},
	}
	if err := conn.WriteJSON(resp); err != nil {
		slog.Error("websocket write error", "error", err)
	}
}
