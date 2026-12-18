// container-gateway is the image's PID 1. Business CLI tools remain available
// by passing their arguments or executing /app/tiku-adapter directly.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/gateway"
	"github.com/itihey/tikuAdapter/internal/proxysource"
)

const runtimeRoot = "/run/tiku-gateway"

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 {
		if len(args) == 1 {
			switch args[0] {
			case "--healthcheck":
				return healthcheck()
			case "--repair-diagnostic-storage":
				root, err := extensionlogs.ContainerLogRoot()
				if err != nil {
					return err
				}
				if err := repairDiagnosticStorage(root); err != nil {
					return fmt.Errorf("cannot repair diagnostic storage: %w; verify the mount, service UID and original receipt database", err)
				}
				return nil
			case "--repair-log-storage":
				const path = "/app/logs"
				before, after, err := repairLogStorage(path)
				if err != nil {
					return fmt.Errorf("cannot repair diagnostic log storage %s: %w; verify the bind mount, ownership and POSIX permissions on the host", path, err)
				}
				fmt.Printf("diagnostic log storage %s: %04o -> %04o\n", path, before.Perm(), after.Perm())
				return nil
			}
		}
		command := exec.Command("/app/tiku-adapter", args...)
		command.Stdin = os.Stdin
		command.Stdout = os.Stdout
		command.Stderr = os.Stderr
		return command.Run()
	}
	settings, err := gateway.NewDatabaseProviders()
	if err != nil {
		return fmt.Errorf("网关数据库配置无效")
	}
	defer settings.Close()
	localAgreementProof, err := newLocalAgreementProof()
	if err != nil {
		return err
	}
	manager := &gateway.Manager{Root: runtimeRoot, CertificateDir: "/etc/nginx/ssl", ConfigDir: "/app/nginx-extra",
		ProxyConfig: gateway.StrictProxyConfig(), LocalAgreementProof: localAgreementProof,
		Report: func(s string) { log.Print(s) }}
	manager.PasswordProvider = settings.Load
	manager.Check = func(path string) error { return nginxCommand("-t", "-c", path) }
	refresh := func() error {
		return refreshGateway(manager, settings.LoadTrustedProxies, proxysource.GatewayStatusFile)
	}
	// Never start with a previous process's trust policy or private proof.
	// Manager restores the last accepted certificate snapshots independently.
	if err = refresh(); err != nil {
		return err
	}
	// active.conf may remain after a container restart, but no master exists yet.
	manager.Reload = func() error { return reloadNginx(manager.ActiveConfig()) }
	backend := exec.Command("/app/tiku-adapter")
	backend.Env = append(os.Environ(), "TIKU_LISTEN_ADDRESS=127.0.0.1:8061", "TIKU_INTERNAL_GATEWAY=1",
		"TIKU_INTERNAL_LOOPBACK_AGREEMENT_PROOF="+localAgreementProof)
	nginx := exec.Command("nginx", "-c", manager.ActiveConfig(), "-g", "daemon off;")
	for _, command := range []*exec.Cmd{backend, nginx} {
		command.Stdout = os.Stdout
		command.Stderr = os.Stderr
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT)
	defer stop()
	stopES := startEmbeddedES(context.WithoutCancel(ctx))
	defer stopES()
	return supervise(ctx, backend, nginx, 3*time.Second, refresh, 10*time.Second)
}

// Keep the last accepted policy during DB outages. Rejected configurations
// must not be retained for a later, unrelated certificate refresh.
func refreshGateway(m *gateway.Manager, load func() ([]string, error), statusPath string) error {
	entries, readErr := load()
	previous := m.ProxyConfig
	if readErr == nil {
		candidate, err := gateway.ProxyConfig(strings.Join(entries, ","))
		if err != nil {
			readErr = err
		} else {
			m.ProxyConfig = candidate
		}
	}
	_, err := m.Refresh(time.Now())
	if err != nil {
		m.ProxyConfig = previous
	}
	if reportErr := proxysource.ReportGateway(statusPath, entries, err != nil || readErr != nil); reportErr != nil {
		return errors.Join(err, reportErr)
	}
	if readErr != nil {
		log.Print("可信代理暂不可用，保留网关已生效配置；首次加载前仅使用真实连接来源")
	}
	return err
}

func nginxCommand(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "nginx", args...)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func nginxWorkers() (map[string]bool, error) {
	data, err := os.ReadFile(filepath.Join(runtimeRoot, "nginx.pid"))
	if err != nil {
		return nil, err
	}
	pid := strings.TrimSpace(string(data))
	if pid == "" || strings.ContainsAny(pid, "/\\") {
		return nil, errors.New("invalid Nginx PID")
	}
	data, err = os.ReadFile("/proc/" + pid + "/task/" + pid + "/children")
	if err != nil {
		return nil, err
	}
	result := map[string]bool{}
	for _, worker := range strings.Fields(string(data)) {
		result[worker] = true
	}
	return result, nil
}

// Nginx's signal command can succeed even when its master rejects a reload.
// A new worker generation confirms that the candidate was actually accepted.
func reloadNginx(config string) error {
	before, err := nginxWorkers()
	if err != nil {
		return err
	}
	if err = nginxCommand("-c", config, "-s", "reload"); err != nil {
		return err
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		after, e := nginxWorkers()
		if e != nil {
			return e
		}
		for worker := range after {
			if !before[worker] {
				return nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("Nginx did not start a new worker generation after reload")
}

func healthcheck() error {
	if err := nginxCommand("-t", "-c", filepath.Join(runtimeRoot, "active.conf")); err != nil {
		return err
	}
	client := &http.Client{Timeout: 3 * time.Second}
	for _, url := range []string{"http://127.0.0.1:8061/readyz", "http://127.0.0.1:8060/readyz", "http://127.0.0.1:8680/readyz"} {
		response, err := client.Get(url)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return fmt.Errorf("health request %s: %s", url, response.Status)
		}
	}
	status, err := gateway.CurrentTLSStatus(runtimeRoot, time.Now())
	if err != nil {
		return err
	}
	fmt.Println(status.Message())
	return nil
}

func supervise(ctx context.Context, backend, nginx *exec.Cmd, interval time.Duration, refresh func() error, grace time.Duration) error {
	if err := backend.Start(); err != nil {
		return fmt.Errorf("start backend: %w", err)
	}
	backendDone := make(chan error, 1)
	go func() { backendDone <- backend.Wait() }()
	if err := nginx.Start(); err != nil {
		_ = backend.Process.Kill()
		<-backendDone
		return fmt.Errorf("start nginx: %w", err)
	}
	nginxDone := make(chan error, 1)
	go func() { nginxDone <- nginx.Wait() }()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	backendExited, nginxExited := false, false
	stop := func() {
		if !nginxExited {
			if err := nginx.Process.Signal(syscall.SIGQUIT); err != nil {
				_ = nginx.Process.Kill()
			}
			select {
			case <-nginxDone:
			case <-time.After(grace):
				_ = nginx.Process.Kill()
				<-nginxDone
			}
		}
		if !backendExited {
			if err := backend.Process.Signal(syscall.SIGTERM); err != nil {
				_ = backend.Process.Kill()
			}
			select {
			case <-backendDone:
			case <-time.After(grace):
				_ = backend.Process.Kill()
				<-backendDone
			}
		}
	}
	defer stop()
	var lastError string
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-backendDone:
			backendExited = true
			return fmt.Errorf("backend exited: %v", err)
		case err := <-nginxDone:
			nginxExited = true
			return fmt.Errorf("nginx exited: %v", err)
		case <-ticker.C:
			if err := refresh(); err != nil {
				if err.Error() != lastError {
					log.Printf("reload skipped; previous configuration retained: %v", err)
					lastError = err.Error()
				}
			} else {
				lastError = ""
			}
		}
	}
}
