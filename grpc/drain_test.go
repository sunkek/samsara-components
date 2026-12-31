package grpc_test

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	grpclib "google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"

	grpccomp "github.com/sunkek/samsara-components/grpc"
)

func unusedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port
}

// A supervisor cancels the context first and then calls Stop, and closes the
// database once Stop returns. Stop must therefore outlast RPCs in flight.
func TestStop_WaitsForInFlightRPCsAfterContextCancel(t *testing.T) {
	for name, lag := range map[string]time.Duration{"at once": 0, "after the watcher": 100 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			port := unusedPort(t)
			comp := grpccomp.New(grpccomp.Config{Host: "127.0.0.1", Port: port})
			entered, release, handled := make(chan struct{}), make(chan struct{}), make(chan struct{})
			comp.Register(func(s *grpclib.Server) {
				s.RegisterService(&grpclib.ServiceDesc{
					ServiceName: "test.Slow",
					HandlerType: (*any)(nil),
					Methods: []grpclib.MethodDesc{{
						MethodName: "Call",
						Handler: func(_ any, _ context.Context, _ func(any) error, _ grpclib.UnaryServerInterceptor) (any, error) {
							close(entered)
							<-release
							close(handled)
							return &emptypb.Empty{}, nil
						},
					}},
				}, struct{}{})
			})

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ready, exited := make(chan struct{}), make(chan error, 1)
			go func() { exited <- comp.Start(ctx, func() { close(ready) }) }()
			<-ready
			conn, err := grpclib.NewClient(fmt.Sprintf("127.0.0.1:%d", port),
				grpclib.WithTransportCredentials(insecure.NewCredentials()))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			go func() {
				_ = conn.Invoke(context.Background(), "/test.Slow/Call", &emptypb.Empty{}, &emptypb.Empty{})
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
				t.Error("Stop returned while an RPC was still being handled")
			}
			if err := <-exited; err != nil {
				t.Errorf("Start: %v", err)
			}
		})
	}
}

// The context watcher and Stop run together on every supervised shutdown.
func TestStop_ConcurrentWithContextCancel(t *testing.T) {
	for range 200 {
		comp := grpccomp.New(grpccomp.Config{Host: "127.0.0.1", Port: unusedPort(t)})
		ctx, cancel := context.WithCancel(context.Background())
		ready, exited := make(chan struct{}), make(chan error, 1)
		go func() { exited <- comp.Start(ctx, func() { close(ready) }) }()
		<-ready
		cancel()
		if err := comp.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := <-exited; err != nil {
			t.Fatal(err)
		}
	}
}
