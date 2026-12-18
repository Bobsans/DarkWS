package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
)

// BroadcastTarget selects connections across all participating servers. Use the constructors
// below. An uninitialized target never selects recipients.
type BroadcastTarget struct {
	all                             bool
	connection, session             string
	groups                          []string
	union                           bool
	exceptConnection, exceptSession string
}

// All selects every socket, including anonymous connections.
func All() BroadcastTarget { return BroadcastTarget{all: true} }

// ToConnection selects a single connection ID.
func ToConnection(id string) BroadcastTarget { return BroadcastTarget{connection: id} }

// ToSession selects all sockets authenticated with this session ID.
func ToSession(id string) BroadcastTarget { return BroadcastTarget{session: id} }

// ToGroup selects members of one group.
func ToGroup(name string) BroadcastTarget { return BroadcastTarget{groups: []string{name}} }

// ToGroups selects a union, delivering at most once to each socket.
func ToGroups(names ...string) BroadcastTarget {
	return BroadcastTarget{groups: uniqueGroups(names), union: true}
}

func uniqueGroups(names []string) []string {
	seen := make(map[string]bool, len(names))
	groups := make([]string, 0, len(names))
	for _, name := range names {
		if !seen[name] {
			seen[name] = true
			groups = append(groups, name)
		}
	}
	return groups
}

// Self selects just the socket that initiated the current request.
func Self(ctx context.Context) BroadcastTarget { return ToConnection(ConnectionID(ctx)) }

// ExceptConnection excludes one connection from a group or group union.
func (t BroadcastTarget) ExceptConnection(id string) BroadcastTarget {
	if t.groups == nil || strings.TrimSpace(id) == "" {
		panic("darkws: expected a group target and connection ID")
	}
	t.exceptConnection = id
	return t
}

// ExceptSession excludes every connection of a session from a group or group union.
func (t BroadcastTarget) ExceptSession(id string) BroadcastTarget {
	if t.groups == nil || strings.TrimSpace(id) == "" {
		panic("darkws: expected a group target and session ID")
	}
	t.exceptSession = id
	return t
}

// Publish sends one notification per matching connection. Omit the payload
// for no data or pass nil for JSON null. Writes already started are bounded
// by BroadcastSendTimeout even if the publisher disconnects.
func (s *Server) Publish(ctx context.Context, target BroadcastTarget, action string, data ...any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validName(action) || len(data) > 1 {
		return errors.New("darkws: expected an action and at most one payload")
	}
	if !target.valid() {
		return ErrInvalidBroadcast
	}
	if target.groups != nil && len(target.groups) == 0 {
		return nil
	}
	var payload json.RawMessage
	if len(data) == 1 {
		if _, empty := data[0].(NoData); !empty {
			raw, err := s.marshal(data[0])
			if err != nil {
				return err
			}
			payload = raw
		}
	}
	s.mu.RLock()
	if s.closed && !s.admittedLocked(ctx) {
		s.mu.RUnlock()
		return http.ErrServerClosed
	}
	b := s.backplane
	local := target.connection != "" && s.connections[target.connection] != nil
	s.mu.RUnlock()
	s.metrics.broadcasts.Add(1)
	if s.local != nil && s.local.published != nil {
		s.local.published(BroadcastMessage{Target: target, Action: action, Data: payload})
	}
	// All subscribers, including this node, deliver their own copy. Only a
	// known local connection can bypass the backplane.
	if b != nil && !local {
		err := b.Publish(ctx, BroadcastMessage{Target: target, Action: action, Data: payload})
		if err != nil {
			s.metrics.publishErrors.Add(1)
			s.log(slog.LevelWarn, "darkws.backplane.publish_failed")
		}
		return err
	}
	return s.deliver(ctx, target, action, payload)
}

func (s *Server) deliver(ctx context.Context, target BroadcastTarget, action string, payload json.RawMessage) error {
	message, err := json.Marshal(envelope{ID: "@", Action: action, Data: payload})
	if err != nil {
		return err
	}
	s.mu.RLock()
	if target.connection != "" {
		c := s.connections[target.connection]
		s.mu.RUnlock()
		if c == nil {
			return nil
		}
		return s.sendBroadcast(c, message)
	}
	recipients := s.recipientsLocked(target)
	s.mu.RUnlock()

	switch len(recipients) {
	case 0:
		return ctx.Err()
	case 1:
		if err := ctx.Err(); err != nil {
			return err
		}
		return errors.Join(s.sendBroadcast(recipients[0], message), ctx.Err())
	}
	return s.fanout(ctx, recipients, message)
}

func (s *Server) fanout(ctx context.Context, recipients []*connection, message []byte) error {
	// Claim one recipient at a time. A stalled write cannot pin the rest of
	// a worker's batch. The caller participates in the same bounded pool.
	var wg sync.WaitGroup
	var once sync.Once
	var firstErr error
	var next atomic.Uint64
	worker := func() {
		defer wg.Done()
		budget := writeBudgets.Get().(*writeBudget)
		defer writeBudgets.Put(budget)
		var delivered uint64
		defer func() { s.metrics.delivered.Add(delivered) }()
		for ctx.Err() == nil {
			i := int(next.Add(1) - 1)
			if i >= len(recipients) {
				return
			}
			if err := budget.write(recipients[i], message, s.opts.BroadcastSendTimeout); err != nil {
				once.Do(func() { firstErr = err })
			} else {
				delivered++
			}
		}
	}
	workers := min(len(recipients), s.opts.MaxConcurrentBroadcastSends)
	wg.Add(workers)
	for range workers - 1 {
		go worker()
	}
	worker()
	wg.Wait()
	return errors.Join(firstErr, ctx.Err())
}

func (s *Server) sendBroadcast(c *connection, message []byte) error {
	err := c.write(c.ctx, message, s.opts.BroadcastSendTimeout)
	if err == nil {
		s.metrics.delivered.Add(1)
	}
	return err
}
