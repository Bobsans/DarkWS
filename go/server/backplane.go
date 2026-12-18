package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"
)

// Backplane transports Redis Protocol 1.0 envelopes. A publication must also
// reach the publisher's subscription. Subscribe waits for readiness and returns
// a handle that stops delivery. Its context governs setup only.
type Backplane interface {
	Publish(context.Context, []byte) error
	Subscribe(context.Context, func(context.Context, []byte) error) (io.Closer, error)
}

// UseBackplane attaches one transport before serving connections. Close releases
// the subscription without closing the application's transport client.
func (s *Server) UseBackplane(ctx context.Context, b Backplane) error {
	return s.UseMessageBackplane(ctx, AsMessageBackplane(b))
}

// UseMessageBackplane registers a typed transport in the same slot as UseBackplane.
func (s *Server) UseMessageBackplane(ctx context.Context, b MessageBackplane) error {
	if s.local != nil {
		return errors.New("darkws: local servers cannot attach a backplane")
	}
	if b == nil {
		return errors.New("darkws: missing backplane")
	}
	if adapter, ok := b.(messageAdapter); ok {
		adapter.invalid = s.invalidBroadcast
		b = adapter
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return http.ErrServerClosed
	}
	if s.attaching || s.backplane != nil {
		s.mu.Unlock()
		return errors.New("darkws: backplane already configured")
	}
	s.attaching = true
	s.workers.Add(1)
	s.mu.Unlock()
	defer s.workers.Done()

	setup, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.stopping, cancel)
	sub, err := b.Subscribe(setup, s.receiveMessage)
	stop()
	cancel()
	if sub == nil && err == nil {
		err = errors.New("darkws: missing subscription handle")
	}
	s.mu.Lock()
	s.attaching = false
	closed := s.closed
	if err == nil && !closed {
		s.backplane = b
		s.subscription = sub
	}
	s.mu.Unlock()
	if err != nil {
		s.log(slog.LevelWarn, "darkws.backplane.subscribe_failed")
		return err
	}
	if closed {
		sub.Close()
		return http.ErrServerClosed
	}
	return nil
}

func (s *Server) receiveMessage(ctx context.Context, m BroadcastMessage) error {
	if err := m.Validate(); err != nil {
		s.invalidBroadcast()
		return err
	}
	s.metrics.received.Add(1)
	// Never republish an incoming message, even if its target is absent locally.
	return s.deliver(ctx, m.Target, m.Action, m.Data)
}

type broadcastWire struct {
	Target   BroadcastTargetType `json:"target"`
	TargetID *string             `json:"targetId"`
	Action   string              `json:"action"`
	Data     json.RawMessage     `json:"data,omitempty"`
	Groups   *[]string           `json:"groups,omitempty"`
	Except   *BroadcastExclusion `json:"except,omitempty"`
}

func marshalBroadcast(t BroadcastTarget, action string, data json.RawMessage) ([]byte, error) {
	msg := broadcastWire{Target: t.Type(), Action: action, Data: data}
	if id := t.ID(); id != "" {
		msg.TargetID = &id
	}
	if msg.Target == TargetGroups {
		msg.Groups = &t.groups
		if except := t.Exclusions(); except != (BroadcastExclusion{}) {
			msg.Except = &except
		}
	}
	return json.Marshal(msg)
}

// Decode routing objects separately from application data. encoding/json's
// default last-key-wins behavior could silently replace a target or exclusion.
func routingFields(wire []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(wire))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return nil, ErrInvalidBroadcast
	}
	fields := make(map[string]json.RawMessage)
	for d.More() {
		field, err := d.Token()
		name, ok := field.(string)
		if err != nil || !ok || fields[name] != nil {
			return nil, ErrInvalidBroadcast
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return nil, ErrInvalidBroadcast
		}
		fields[name] = raw
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') || len(bytes.TrimSpace(wire[d.InputOffset():])) != 0 {
		return nil, ErrInvalidBroadcast
	}
	return fields, nil
}

func unmarshalBroadcast(wire []byte) (BroadcastTarget, string, json.RawMessage, error) {
	fields, err := routingFields(wire)
	var target BroadcastTarget
	var kind *BroadcastTargetType
	var action string
	// In particular, a missing or null target must never default to All (0).
	if err != nil || !utf8.Valid(wire) ||
		json.Unmarshal(fields["target"], &kind) != nil || kind == nil ||
		json.Unmarshal(fields["action"], &action) != nil || strings.TrimSpace(action) == "" ||
		fields["targetId"] == nil {
		return target, "", nil, ErrInvalidBroadcast
	}
	for name := range fields {
		switch name {
		case "target", "targetId", "action", "data", "groups", "except":
		default:
			return target, "", nil, ErrInvalidBroadcast
		}
	}
	if *kind != TargetGroups && (fields["groups"] != nil || fields["except"] != nil) {
		return target, "", nil, ErrInvalidBroadcast
	}
	if (*kind == TargetAll || *kind == TargetGroups) && string(fields["targetId"]) != "null" {
		return target, "", nil, ErrInvalidBroadcast
	}
	switch *kind {
	case TargetAll:
		target = All()
	case TargetConnection, TargetSession, TargetGroup:
		var id string
		if json.Unmarshal(fields["targetId"], &id) != nil || strings.TrimSpace(id) == "" {
			return target, "", nil, ErrInvalidBroadcast
		}
		switch *kind {
		case TargetConnection:
			target = ToConnection(id)
		case TargetSession:
			target = ToSession(id)
		case TargetGroup:
			target = ToGroup(id)
		}
	case TargetGroups:
		var groups []string
		if json.Unmarshal(fields["groups"], &groups) != nil || groups == nil {
			return target, "", nil, ErrInvalidBroadcast
		}
		for _, group := range groups {
			if strings.TrimSpace(group) == "" {
				return target, "", nil, ErrInvalidBroadcast
			}
		}
		target = ToGroups(groups...)
		if raw := fields["except"]; raw != nil {
			except, err := routingFields(raw)
			if err != nil {
				return target, "", nil, ErrInvalidBroadcast
			}
			for key, rawID := range except {
				var id string
				if json.Unmarshal(rawID, &id) != nil || strings.TrimSpace(id) == "" {
					return target, "", nil, ErrInvalidBroadcast
				}
				switch key {
				case "connectionId":
					target = target.ExceptConnection(id)
				case "sessionId":
					target = target.ExceptSession(id)
				default:
					return target, "", nil, ErrInvalidBroadcast
				}
			}
		}
	default:
		return target, "", nil, ErrInvalidBroadcast
	}
	return target, action, fields["data"], nil
}
