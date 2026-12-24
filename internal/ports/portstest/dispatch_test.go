package portstest

import (
	"context"
	"errors"
	"testing"

	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

func TestGatewayStubNilDefaults(t *testing.T) {
	var gw ports.Gateway = &GatewayStub{}
	if _, err := gw.Login(t.Context(), member.LoginInput{}); err != nil {
		t.Fatalf("nil 字段应返回零值与 nil 错误, got %v", err)
	}
	if _, err := gw.Me(t.Context()); err != nil {
		t.Fatalf("got %v", err)
	}
	if keys, err := gw.List(t.Context()); keys != nil || err != nil {
		t.Fatalf("got %v/%v", keys, err)
	}
}

func TestGatewayStubCustomFunc(t *testing.T) {
	wantErr := ports.NewBusinessError(1001, "用户名或密码错误", "")
	gw := &GatewayStub{
		LoginFunc: func(_ context.Context, _ member.LoginInput) (ports.Tokens, error) {
			return ports.Tokens{}, wantErr
		},
	}
	_, err := gw.Login(t.Context(), member.LoginInput{})
	if !errors.Is(err, wantErr) {
		t.Fatalf("got %v, want %v", err, wantErr)
	}
}

func TestDispatcherStubQueue(t *testing.T) {
	var d ports.Dispatcher = &DispatcherStub{}
	q := d.(*DispatcherStub)

	if q.Pending() != 0 {
		t.Fatal("初始队列应为空")
	}
	ran := 0
	d.Update(func() { ran += 1 })
	d.Update(func() { ran += 10 })
	if q.Pending() != 2 || ran != 0 {
		t.Fatalf("入队后 pending=%d ran=%d", q.Pending(), ran)
	}
	if !q.RunOne() || ran != 1 {
		t.Fatalf("RunOne 后 ran=%d", ran)
	}
	if n := q.RunAll(); n != 1 || ran != 11 {
		t.Fatalf("RunAll 执行 %d 个, ran=%d", n, ran)
	}
	if q.RunOne() || q.Pending() != 0 {
		t.Fatal("队列耗尽后 RunOne 应返回 false")
	}
}

func TestMemTokenStore(t *testing.T) {
	store := &MemTokenStore{}
	if _, err := store.Load(t.Context()); !errors.Is(err, ports.ErrNoSession) {
		t.Fatalf("初始应无会话, got %v", err)
	}
	tokens := NewTokens()
	if err := store.Save(t.Context(), tokens); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := store.Load(t.Context())
	if err != nil || got != tokens {
		t.Fatalf("got %v/%v", got, err)
	}
	if store.SaveCount() != 1 {
		t.Fatalf("saveCount = %d", store.SaveCount())
	}
	if err := store.Clear(t.Context()); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if _, err := store.Load(t.Context()); !errors.Is(err, ports.ErrNoSession) {
		t.Fatalf("清空后应无会话, got %v", err)
	}
}
