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
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	ssmbackend "github.com/jmurray2011/testease/internal/backend/ssm"
	"github.com/jmurray2011/testease/internal/library"
	"github.com/jmurray2011/testease/internal/webauth"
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
			"Without --auth it has no sign-in, and a page served here starts runs with\n" +
			"your credentials, so --addr must be a loopback address.\n\n" +
			"With --auth it is a shared server: people sign in through the team's OpenID\n" +
			"Connect provider, users and sessions are kept in PostgreSQL, and only the\n" +
			"operators the auth file names may judge records or start runs. Serve it over\n" +
			"HTTPS, with --tls-cert and --tls-key or behind a proxy that terminates TLS.\n\n" +
			"With --library s3://bucket/prefix, operators upload the files scenarios\n" +
			"consume on the Inputs page, and the run form binds each input to one of\n" +
			"them by SHA-256. Runs fetch them with --aws-profile's account.\n\n" +
			"--scenario-root may be s3://bucket/prefix: scenarios then live in S3, the\n" +
			"server runs from a copy it pulls, and edits made on the pages are saved to\n" +
			"S3 with the editor's email. Turn on bucket versioning to keep history.",
		Args: cobra.NoArgs,
		RunE: doServe,
	}
	cmd.Flags().String("addr", envOr("TESTEASE_SERVE_ADDR", "127.0.0.1:7357"), "address to listen on; loopback only without --auth")
	cmd.Flags().String("auth", envOr("TESTEASE_SERVE_AUTH", ""), "auth file: sign-in through OIDC, users in PostgreSQL, operators named")
	cmd.Flags().String("tls-cert", "", "TLS certificate file, to serve HTTPS itself")
	cmd.Flags().String("tls-key", "", "TLS key file, with --tls-cert")
	cmd.Flags().String("library", envOr("TESTEASE_LIBRARY", ""), "s3://bucket/prefix to keep uploaded inputs in")
	cmd.Flags().String("aws-profile", os.Getenv("TESTEASE_AWS_PROFILE"), "AWS profile for the library, passed to the runs started here")
	cmd.Flags().String("aws-region", os.Getenv("TESTEASE_AWS_REGION"), "AWS region, passed to the runs started here")
	return cmd
}

func doServe(cmd *cobra.Command, _ []string) error {
	addr := flagString(cmd, "addr")
	authFile := flagString(cmd, "auth")
	if err := webui.CheckAddr(addr, authFile != ""); err != nil {
		return err
	}
	cert, key := flagString(cmd, "tls-cert"), flagString(cmd, "tls-key")
	if (cert == "") != (key == "") {
		return errors.New("--tls-cert and --tls-key go together")
	}
	runsDir, err := filepath.Abs(flagString(cmd, "runs-dir"))
	if err != nil {
		return err
	}
	root := flagString(cmd, "scenario-root")
	remoteRoot := ""
	if strings.HasPrefix(root, "s3://") {
		// Scenarios live in S3; runs start from a copy pulled into the runs
		// directory.
		remoteRoot, root = root, filepath.Join(runsDir, ".testease-web", "scenarios")
	} else if root != "" {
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
	s := &webui.Server{
		RunsDir: runsDir, ScenarioRoot: root, Testease: self, Version: toolRef().Version,
		AWSProfile: flagString(cmd, "aws-profile"), AWSRegion: flagString(cmd, "aws-region"),
	}
	if remoteRoot != "" {
		if s.AWSProfile == "" {
			return errors.New("an s3:// --scenario-root needs --aws-profile (or TESTEASE_AWS_PROFILE): testease will not pick an account for you")
		}
		lib := flagString(cmd, "library")
		if lib != "" && strings.HasPrefix(strings.TrimSuffix(lib, "/")+"/", strings.TrimSuffix(remoteRoot, "/")+"/") {
			return fmt.Errorf("the library %s is inside the scenario root %s, so every input would be pulled as a scenario: give scenarios their own prefix, such as %s",
				lib, remoteRoot, strings.TrimSuffix(lib, "/")+"/scenarios")
		}
		s.Scenarios, err = library.NewScenarios(remoteRoot, ssmbackend.Client{Profile: s.AWSProfile, Region: s.AWSRegion})
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
		versioned, verr := s.Scenarios.Versioned(ctx)
		perr := s.Scenarios.Pull(ctx, root)
		cancel()
		if perr != nil {
			return perr
		}
		switch {
		case verr != nil:
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "could not tell whether %s keeps versions: %v\n", remoteRoot, verr)
		case !versioned:
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s does not keep versions: turn on bucket versioning, or a save overwrites the version before it for good\n", remoteRoot)
		}
		s.ScenarioRoot = root
	}
	if lib := flagString(cmd, "library"); lib != "" {
		if s.AWSProfile == "" {
			return errors.New("--library needs --aws-profile (or TESTEASE_AWS_PROFILE): testease will not pick an account for you")
		}
		s.Library, err = library.New(lib, ssmbackend.Client{Profile: s.AWSProfile, Region: s.AWSRegion})
		if err != nil {
			return err
		}
	}
	if authFile != "" {
		cfg, err := webauth.LoadConfig(authFile)
		if err != nil {
			return err
		}
		log, err := logger(cmd)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
		auth, err := webauth.Open(ctx, cfg, log)
		cancel()
		if err != nil {
			return err
		}
		defer auth.Close()
		s.SignIn = &webui.SignIn{Handler: auth.Handler, Path: auth.SignInPath, Email: auth.Email}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "sign-in through %s; register this redirect URL with it: %s\n", cfg.OIDC.Issuer, cfg.CallbackURL())
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	scheme := "http"
	if cert != "" {
		scheme = "https"
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "testease web interface on %s://%s\nruns directory %s\n", scheme, ln.Addr(), runsDir)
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
	serve := func() error { return srv.Serve(ln) }
	if cert != "" {
		serve = func() error { return srv.ServeTLS(ln, cert, key) }
	}
	if err := serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
