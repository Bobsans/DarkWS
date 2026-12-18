package server

import (
	"context"
	"fmt"
	"strconv"
	"testing"
)

// Hold the recipient count constant as unrelated local connections grow.
// Measure selection only, without serialization or socket I/O.
func BenchmarkIndexedRecipients(b *testing.B) {
	for _, total := range []int{100, 10000} {
		s := New(nil)
		for i := range total {
			id := strconv.Itoa(i)
			group := "other"
			session := id
			if i < 5 {
				group = "team"
				session = "selected"
			}
			c := &connection{server: s, id: id, ctx: context.Background()}
			s.connections[id] = c
			s.replaceSessionLocked(c, &Session{ID: session, Groups: []string{group}})
		}
		for _, tc := range []struct {
			name   string
			target BroadcastTarget
		}{
			{"session", ToSession("selected")},
			{"group", ToGroup("team")},
			{"union", ToGroups("team", "empty")},
		} {
			b.Run(fmt.Sprintf("%s/%d", tc.name, total), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					s.mu.RLock()
					selected := s.recipientsLocked(tc.target)
					s.mu.RUnlock()
					if len(selected) != 5 {
						b.Fatal("unexpected recipient count")
					}
				}
			})
		}
	}
}
