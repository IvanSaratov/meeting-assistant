package main

import (
	"context"
	"testing"
	"time"
)

func TestRunStopsOnContextDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	result := make(chan error, 1)
	go func() { result <- run(ctx, "127.0.0.1:0") }()

	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("ошибка HTTP-сервера: %v", err)
		}
		if ctx.Err() != context.DeadlineExceeded {
			t.Fatal("сервер завершился до истечения контекста")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("сервер не завершился после отмены контекста")
	}
}
