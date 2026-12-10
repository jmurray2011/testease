package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/jmurray2011/testease/internal/webui"
)

// stopWait is how long the server waits, once asked to exit, for the runs it
// started to stop cleanly.
const stopWait = 2 * time.Minute

func serveCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "browse records and start runs from a web browser",
		Long: "Serve the web interface: the records under the runs directory, read in a\n" +
			"browser, and scenarios started from it with this testease binary.\n\n" +
			"It listens on this machine only. There is no login, and a page served here\n" +
			"starts runs with your credentials, so --addr must be a loopback address.",
		Args: cobra.NoArgs,
		RunE: doServe,
	}
	cmd.Flags().String("addr", envOr("TESTEASE_SERVE_ADDR", "127.0.0.1:7357"), "loopback address to listen on")
	return cmd
}

func doServe(cmd *cobra.Command, _ []string) error {
	addr := flagString(cmd, "addr")
	if err := webui.LoopbackAddr(addr); err != nil {
		return err
	}
	runsDir, err := filepath.Abs(flagString(cmd, "runs-dir"))
	if err != nil {
		return err
	}
	root := flagString(cmd, "scenario-root")
	if root != "" {
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			root = ""
		}
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find this testease binary: %w", err)
	}
	s := &webui.Server{RunsDir: runsDir, ScenarioRoot: root, Testease: self, Version: toolRef().Version}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "testease web interface on http://%s\nruns directory %s\n", ln.Addr(), runsDir)
	if root == "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "no scenario root: records can be read and judged, but runs cannot be started (set --scenario-root)")
	}

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		// A second Ctrl+C ends the server at once.
		stop()
		if n := s.Running(); n > 0 {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "stopping %d run(s) started here, so their records close and their targets are released\n", n)
		}
		shutdown, cancel := context.WithTimeout(context.Background(), stopWait)
		defer cancel()
		s.StopJobs(shutdown)
		_ = srv.Shutdown(shutdown)
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
