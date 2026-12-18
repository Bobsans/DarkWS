package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func TestOneWayWritesBypassPendingLimitAndPolicy(t *testing.T) {
	c, ws, _ := open(t, Options{MaxPending: 1, RequestOptions: func(action string) RequestOptions {
		if action != "pending" {
			t.Errorf("unexpected policy for %s", action)
		}
		return RequestOptions{}
	}})
	ctx := t.Context()
	pending := call(ctx, c, "pending")
	req := readCall(t, ws)
	if err := c.Send(ctx, map[string]int{"n": 1}); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, ws); got != `{"n":1}` {
		t.Fatal(got)
	}
	if err := c.Send(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, ws); got != `"hello"` {
		t.Fatal(got)
	}
	if err := c.SendText(ctx, "plain"); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, ws); got != "plain" {
		t.Fatal(got)
	}
	for _, args := range [][]any{nil, {nil}} {
		if err := c.SendAction(ctx, "track", args...); err != nil {
			t.Fatal(err)
		}
		frame := readCall(t, ws)
		if string(frame["action"]) != `"track"` || string(frame["id"]) == string(req["id"]) || (args == nil) != (frame["data"] == nil) {
			t.Fatalf("wrong send envelope: %v", frame)
		}
		send(t, ws, fmt.Sprintf(`{"id":%s,"error":"ignored"}`, frame["id"]))
	}
	if c.PendingRequestCount() != 1 {
		t.Fatal("unexpected pending count")
	}
	send(t, ws, fmt.Sprintf(`{"id":%s,"data":7}`, req["id"]))
	if r := await(t, pending); r.err != nil || string(r.data) != "7" {
		t.Fatal(r)
	}
}

func TestSendValidationAndClose(t *testing.T) {
	c, err := New("ws://example.invalid", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	for _, err := range []error{
		c.SendText(ctx, "auth:token"), c.SendText(ctx, "logout"), c.SendText(ctx, string([]byte{0xff})),
		c.Send(ctx, make(chan int)), c.SendAction(ctx, ""), c.SendAction(ctx, "a", 1, 2), c.SendAction(ctx, "a", make(chan int)),
		c.Send(stopped, nil), c.SendText(stopped, "text"), c.SendAction(stopped, "test"),
	} {
		if err == nil {
			t.Fatal("bad send accepted")
		}
	}
	if c.State() != Disconnected {
		t.Fatal("invalid send opened socket")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.SendAction(ctx, "test"); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

func TestTypedSubscriptionReportsErrorsAndContinues(t *testing.T) {
	reported := make(chan error, 4)
	c, ws, _ := open(t, Options{OnError: func(err error) { reported <- err }})
	sub, err := Subscribe[*int](c, "n")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	send(t, ws, `{"id":"@","action":"n"}`)
	send(t, ws, `{"id":"@","action":"n","data":"invalid"}`)
	send(t, ws, `{"id":"@","action":"n","data":null}`)
	send(t, ws, `{"id":"@","action":"n","data":42}`)
	var notification *NotificationError
	if err := await(t, reported); !errors.As(err, &notification) || notification.Action != "n" || !errors.Is(err, ErrNoData) {
		t.Fatal(err)
	}
	var mismatch *json.UnmarshalTypeError
	if err := await(t, reported); !errors.As(err, &mismatch) {
		t.Fatal(err)
	}
	if await(t, sub.C) != nil {
		t.Fatal("null payload changed")
	}
	if n := await(t, sub.C); n == nil || *n != 42 || sub.Err() != nil {
		t.Fatal("valid event lost")
	}
	sub.Close()
	sub.Close()
	if _, ok := <-sub.C; ok {
		t.Fatal("channel still open")
	}
}

func TestBlockedTypedSubscriptionDoesNotBlockSocket(t *testing.T) {
	c, ws, _ := open(t, Options{SubscriptionBuffer: 1})
	sub, err := Subscribe[int](c, "slow")
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		send(t, ws, `{"id":"@","action":"slow","data":7}`)
	}
	pending := call(t.Context(), c, "read")
	request := readCall(t, ws)
	send(t, ws, fmt.Sprintf(`{"id":%s,"data":1}`, request["id"]))
	if r := await(t, pending); r.err != nil {
		t.Fatal(r.err)
	}
	if !errors.Is(sub.Err(), ErrSlowConsumer) {
		t.Fatal(sub.Err())
	}
	for range sub.C {
	}
}

type panicOnDecode struct{}

func (*panicOnDecode) UnmarshalJSON([]byte) error { panic("untrusted") }
func TestSubscriptionDecoderPanicIsIsolated(t *testing.T) {
	reported := make(chan error, 1)
	c, ws, _ := open(t, Options{OnError: func(err error) { reported <- err }})
	sub, err := Subscribe[panicOnDecode](c, "event")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	send(t, ws, `{"id":"@","action":"event","data":1}`)
	if err := await(t, reported); err.Error() != "darkws: cannot decode notification" || c.State() != Connected {
		t.Fatal(err)
	}
}
