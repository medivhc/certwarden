//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/cliui"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/tracing"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const serviceName = "certwarden-agent"

func runServiceCommand(ui *cliui.UI, configPath string, args []string) error {
	if len(args) != 1 {
		return usageErrHint("run 'warden-agent help service' for usage",
			"service: expected install, uninstall, start, stop, or status")
	}
	switch args[0] {
	case "install":
		return installService(ui, configPath)
	case "uninstall":
		return uninstallService(ui)
	case "start":
		return startService(ui)
	case "stop":
		return stopService(ui)
	case "status":
		return serviceStatus(ui)
	default:
		return usageErrHint("run 'warden-agent help service' for usage", "service: unknown action %q", args[0])
	}
}

func installService(ui *cliui.UI, configPath string) error {
	if _, err := os.Stat(configPath); err != nil {
		return withHint(err, "install the packaged agent.yaml before registering the service")
	}
	exe, err := os.Executable()
	if err != nil {
		return withHint(err, "run the installer from the final warden-agent.exe location")
	}
	manager, err := mgr.Connect()
	if err != nil {
		return withHint(err, "service install requires an elevated (Administrator) prompt")
	}
	defer manager.Disconnect()
	if existing, err := manager.OpenService(serviceName); err == nil {
		existing.Close()
		return fmt.Errorf("service %s is already installed", serviceName)
	}
	service, err := manager.CreateService(serviceName, exe, mgr.Config{
		DisplayName:      "certwarden agent",
		Description:      "certwarden certificate distribution agent",
		StartType:        mgr.StartAutomatic,
		DelayedAutoStart: true,
	}, "run", "--config", configPath)
	if err != nil {
		return fmt.Errorf("create service: %w", err)
	}
	defer service.Close()
	ui.Printf("installed service %s\n", serviceName)
	ui.Printf("config: %s\n", configPath)
	return nil
}

func uninstallService(ui *cliui.UI) error {
	manager, err := mgr.Connect()
	if err != nil {
		return withHint(err, "service uninstall requires an elevated (Administrator) prompt")
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(serviceName)
	if err != nil {
		return fmt.Errorf("open service %s: %w", serviceName, err)
	}
	defer service.Close()
	if status, err := service.Query(); err == nil && status.State != svc.Stopped {
		_, _ = service.Control(svc.Stop)
		_ = waitForService(service, svc.Stopped, 30*time.Second)
	}
	if err := service.Delete(); err != nil {
		return fmt.Errorf("delete service: %w", err)
	}
	ui.Printf("uninstalled service %s\n", serviceName)
	return nil
}

func startService(ui *cliui.UI) error {
	manager, err := mgr.Connect()
	if err != nil {
		return withHint(err, "service start requires an elevated (Administrator) prompt")
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(serviceName)
	if err != nil {
		return fmt.Errorf("open service %s: %w", serviceName, err)
	}
	defer service.Close()
	if err := service.Start(); err != nil {
		return fmt.Errorf("start service: %w", err)
	}
	ui.Printf("started service %s\n", serviceName)
	return nil
}

func stopService(ui *cliui.UI) error {
	manager, err := mgr.Connect()
	if err != nil {
		return withHint(err, "service stop requires an elevated (Administrator) prompt")
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(serviceName)
	if err != nil {
		return fmt.Errorf("open service %s: %w", serviceName, err)
	}
	defer service.Close()
	if _, err := service.Control(svc.Stop); err != nil {
		return fmt.Errorf("stop service: %w", err)
	}
	if err := waitForService(service, svc.Stopped, 30*time.Second); err != nil {
		return err
	}
	ui.Printf("stopped service %s\n", serviceName)
	return nil
}

func serviceStatus(ui *cliui.UI) error {
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(serviceName)
	if err != nil {
		return fmt.Errorf("service %s is not installed: %w", serviceName, err)
	}
	defer service.Close()
	status, err := service.Query()
	if err != nil {
		return err
	}
	ui.Printf("%s: state=%s pid=%d\n", serviceName, serviceState(status.State), status.ProcessId)
	return nil
}

func waitForService(service *mgr.Service, want svc.State, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		status, err := service.Query()
		if err != nil {
			return err
		}
		if status.State == want {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for service state %s", serviceState(want))
}

func serviceState(state svc.State) string {
	switch state {
	case svc.Stopped:
		return "stopped"
	case svc.StartPending:
		return "start_pending"
	case svc.StopPending:
		return "stop_pending"
	case svc.Running:
		return "running"
	case svc.ContinuePending:
		return "continue_pending"
	case svc.PausePending:
		return "pause_pending"
	case svc.Paused:
		return "paused"
	default:
		return fmt.Sprintf("state_%d", state)
	}
}

// maybeRunAsService is called before normal CLI dispatch. The Windows service
// manager starts warden-agent with the arguments recorded at install time, so
// we re-read --config here instead of relying on a terminal.
func maybeRunAsService() (bool, error) {
	isService, err := svc.IsWindowsService()
	if err != nil || !isService {
		return false, err
	}
	configPath := serviceConfigPath(os.Args[1:])
	cfg, err := config.LoadAgent(configPath)
	if err != nil {
		return true, err
	}
	if envFlag("CERTWARDEN_NO_HOOKS") || hasFlag(os.Args[1:], "--no-hooks") {
		cfg.HooksDisabled = true
	}
	rt, err := tracing.InitFromEnv()
	if err != nil {
		return true, err
	}
	defer rt.Close()
	return true, svc.Run(serviceName, &serviceHandler{cfg: cfg})
}

func serviceConfigPath(args []string) string {
	for i, arg := range args {
		if strings.HasPrefix(arg, "--config=") {
			return strings.TrimPrefix(arg, "--config=")
		}
		if arg == "--config" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return config.DefaultAgentConfigPath()
}

func hasFlag(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

type serviceHandler struct {
	cfg *config.AgentConfig
}

func (h *serviceHandler) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	changes <- svc.Status{State: svc.StartPending}
	runner, err := newRunner(h.cfg)
	if err != nil {
		return false, 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()
	changes <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case request := <-requests:
			switch request.Cmd {
			case svc.Stop, svc.Shutdown:
				changes <- svc.Status{State: svc.StopPending}
				cancel()
				<-done
				return false, 0
			}
		case err := <-done:
			if err != nil {
				return false, 1
			}
			return false, 0
		}
	}
}
