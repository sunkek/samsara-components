package fiber_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	gf "github.com/gofiber/fiber/v3"

	fibercomp "github.com/sunkek/samsara-components/fiber"
)

// A supervisor cancels the context first and then calls Stop, and closes the
// database once Stop returns. Stop must therefore outlast requests in flight.
func TestStop_WaitsForInFlightRequestsAfterContextCancel(t *testing.T) {
	for name, lag := range map[string]time.Duration{"at once": 0, "after the watcher": 100 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			port := ln.Addr().(*net.TCPAddr).Port
			_ = ln.Close()

			comp := fibercomp.New(fibercomp.Config{Host: "127.0.0.1", Port: port, LoggerFormat: "-"})
			entered, release, handled := make(chan struct{}), make(chan struct{}), make(chan struct{})
			comp.Register(func(r gf.Router) {
				r.Get("/slow", func(c gf.Ctx) error {
					close(entered)
					<-release
					close(handled)
					return c.SendStatus(http.StatusNoContent)
				})
			})

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ready, exited := make(chan struct{}), make(chan error, 1)
			go func() { exited <- comp.Start(ctx, func() { close(ready) }) }()
			<-ready
			go func() {
				resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/v1/slow", port))
				if err == nil {
					_ = resp.Body.Close()
				}
			}()
			<-entered

			cancel()
			time.Sleep(lag)
			time.AfterFunc(300*time.Millisecond, func() { close(release) })
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer stopCancel()
			if err := comp.Stop(stopCtx); err != nil {
				t.Errorf("Stop: %v", err)
			}
			select {
			case <-handled:
			default:
				t.Error("Stop returned while a request was still being handled")
			}
			if err := <-exited; err != nil {
				t.Errorf("Start: %v", err)
			}
		})
	}
}
