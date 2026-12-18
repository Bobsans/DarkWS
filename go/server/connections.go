package server

import (
	"context"
	"strings"
)

// Connection is a local snapshot. Session is nil for anonymous sockets.
// Its group slice is independent. Session.Value must remain immutable.
type Connection struct {
	ID      string
	Session *Session
	// Compare immutable session identities, including re-login with the same ID.
	revision *Session
}

func snapshot(id string, session *Session) Connection {
	return Connection{ID: id, Session: session.clone(), revision: session}
}

// ConnectionFromContext captures the same session revision as the action or hook.
// Use this instead of looking up a live ID when applying work begun by a request.
func ConnectionFromContext(ctx context.Context) (Connection, bool) {
	info, ok := ctx.Value(callKey{}).(*call)
	if !ok {
		return Connection{}, false
	}
	return snapshot(info.connectionID, info.session), true
}

// Connections provides thread-safe snapshots of one server instance.
type Connections struct{ s *Server }

// Connections returns a view of the local registry, including when Redis is enabled.
func (s *Server) Connections() Connections { return Connections{s: s} }

// Find reports whether a local socket is registered.
func (r Connections) Find(id string) (Connection, bool) {
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	c := r.s.connections[id]
	if c == nil || c.ctx.Err() != nil {
		return Connection{}, false
	}
	return snapshot(c.id, c.session), true
}

// GetAll returns a snapshot of all local connections in unspecified order.
func (r Connections) GetAll() []Connection {
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	result := make([]Connection, 0, len(r.s.connections))
	for _, c := range r.s.connections {
		if c.ctx.Err() == nil {
			result = append(result, snapshot(c.id, c.session))
		}
	}
	return result
}

// GetBySession selects the local sockets of a single authenticated session.
func (r Connections) GetBySession(id string) []Connection {
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	return r.s.sessions[id].snapshots()
}

// GetByGroup selects the local members of one group.
func (r Connections) GetByGroup(group string) []Connection {
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	return r.s.groups[group].snapshots()
}

// Refresh replaces only the groups of an authenticated snapshot. It returns
// false for an invalid group, stale session, changed ID or closing connection.
// A successful refresh creates a new revision. Read a fresh snapshot to edit again.
func (r Connections) Refresh(conn Connection) bool {
	if conn.revision == nil || conn.Session == nil || conn.Session.ID != conn.revision.ID {
		return false
	}
	groups := uniqueGroups(conn.Session.Groups)
	for _, name := range groups {
		if strings.TrimSpace(name) == "" {
			return false
		}
	}
	s := r.s
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.connections[conn.ID]
	if s.closed || c == nil || c.draining() || c.ctx.Err() != nil || c.session != conn.revision {
		return false
	}
	next := *c.session
	next.Groups = groups
	s.replaceSessionLocked(c, &next)
	return true
}

type members map[*connection]struct{}
type connectionIndex map[string]members

func (m members) snapshots() []Connection {
	result := make([]Connection, 0, len(m))
	for c := range m {
		if c.ctx.Err() == nil {
			result = append(result, snapshot(c.id, c.session))
		}
	}
	return result
}

func (idx connectionIndex) add(key string, c *connection) {
	if idx[key] == nil {
		idx[key] = make(members)
	}
	idx[key][c] = struct{}{}
}

func (idx connectionIndex) remove(key string, c *connection) {
	delete(idx[key], c)
	if len(idx[key]) == 0 {
		delete(idx, key)
	}
}

// Registration, reauthentication, group refresh and removal share one lock
// so a publication never sees a mixture of two session revisions.
func (s *Server) replaceSessionLocked(c *connection, next *Session) {
	if prev := c.session; prev != nil {
		s.sessions.remove(prev.ID, c)
		for _, group := range prev.Groups {
			s.groups.remove(group, c)
		}
	}
	c.session = next
	if next != nil {
		s.sessions.add(next.ID, c)
		for _, group := range next.Groups {
			s.groups.add(group, c)
		}
	}
}

// recipientsLocked resolves a target under a read lock. No network I/O runs here.
func (s *Server) recipientsLocked(t BroadcastTarget) []*connection {
	if t.all {
		// All connections are independent of session membership. A snapshot
		// stays immutable until the last in-flight publisher releases it.
		if cached := s.allRecipients.Load(); cached != nil {
			return *cached
		}
		result := make([]*connection, 0, len(s.connections))
		for _, c := range s.connections {
			result = append(result, c)
		}
		// Holding RLock prevents registration or removal racing with this store.
		s.allRecipients.Store(&result)
		return result
	}
	if t.session != "" {
		set := s.sessions[t.session]
		result := make([]*connection, 0, len(set))
		for c := range set {
			result = append(result, c)
		}
		return result
	}
	var result []*connection
	if len(t.groups) == 1 {
		result = make([]*connection, 0, len(s.groups[t.groups[0]]))
	}
	var seen members
	if len(t.groups) > 1 {
		seen = make(members)
	}
	for _, name := range t.groups {
		for c := range s.groups[name] {
			if c.id == t.exceptConnection || c.session.ID == t.exceptSession {
				continue
			}
			if seen != nil {
				if _, ok := seen[c]; ok {
					continue
				}
				seen[c] = struct{}{}
			}
			result = append(result, c)
		}
	}
	return result
}
