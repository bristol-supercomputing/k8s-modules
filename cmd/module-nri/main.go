// Command module-nri is the module system's NRI plugin. It runs as a
// DaemonSet on every node.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/containerd/nri/pkg/stub"
	"github.com/go-logr/logr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	v1 "github.com/isambard-sc/k8s-modules/api/v1alpha1"
	"github.com/isambard-sc/k8s-modules/internal/nri"
)

func main() {
	var socket, idx, probeAddr string
	flag.StringVar(&socket, "nri-socket", "/var/run/nri/nri.sock", "NRI socket.")
	flag.StringVar(&idx, "plugin-index", "50", "NRI plugin index.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "Health probe endpoint address; 0 disables it.")
	opts := zap.Options{}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))
	log := ctrl.Log.WithName("module-nri")
	if err := run(log, socket, idx, probeAddr); err != nil {
		log.Error(err, "exiting")
		os.Exit(1)
	}
}

func run(log logr.Logger, socket, idx, probeAddr string) error {
	sigCtx := ctrl.SetupSignalHandler()
	ctx, cancel := context.WithCancel(sigCtx)
	defer cancel()

	var ready, closed atomic.Bool
	errCh := make(chan error, 1)
	if probeAddr != "0" {
		mux := http.NewServeMux()
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
			if ready.Load() {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		srv := &http.Server{Addr: probeAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		go func() {
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				select {
				case errCh <- err:
				default:
				}
				cancel()
			}
		}()
		defer func() {
			shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer shutCancel()
			_ = srv.Shutdown(shutCtx)
		}()
	}

	p := &nri.Plugin{Log: log, Adjuster: &nri.Adjuster{}}
	s, err := stub.New(p,
		stub.WithPluginName(v1.NRIPluginName),
		stub.WithPluginIdx(idx),
		stub.WithSocketPath(socket),
		stub.WithOnClose(func() {
			ready.Store(false)
			closed.Store(true)
			cancel()
		}),
	)
	if err != nil {
		return err
	}
	if err := s.Start(ctx); err != nil {
		return err
	}
	ready.Store(true)

	<-ctx.Done()
	ready.Store(false)
	s.Stop()
	s.Wait()
	select {
	case err := <-errCh:
		return err
	default:
	}
	if sigCtx.Err() == nil && closed.Load() {
		return fmt.Errorf("NRI connection closed")
	}
	return nil
}
