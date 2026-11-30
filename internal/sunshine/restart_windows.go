package sunshine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func shellCommand(ctx context.Context, s string) *exec.Cmd {
	return exec.CommandContext(ctx, "cmd.exe", "/C", s)
}

// sunshineService is the Windows service Sunshine's installer creates.
const sunshineService = "SunshineService"

const serviceRights = windows.SERVICE_START | windows.SERVICE_STOP | windows.SERVICE_QUERY_STATUS

// DefaultRestarter restarts SunshineService when this account may stop and
// start it (an administrator, or rights given to the account); otherwise
// restarts are not supported.
func DefaultRestarter() (Restarter, string) {
	s, err := openService()
	if err != nil {
		return nil, fmt.Sprintf("service %s: %v (run Sunlight with the right to restart it, or set --sunshine-restart-cmd)", sunshineService, err)
	}
	s.Close()
	return serviceRestarter{}, ""
}

func openService() (*mgr.Service, error) {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, err
	}
	defer windows.CloseServiceHandle(m)
	name, err := windows.UTF16PtrFromString(sunshineService)
	if err != nil {
		return nil, err
	}
	h, err := windows.OpenService(m, name, serviceRights)
	if err != nil {
		return nil, err
	}
	return &mgr.Service{Name: sunshineService, Handle: h}, nil
}

type serviceRestarter struct{}

func (serviceRestarter) String() string { return "service " + sunshineService }

func (serviceRestarter) Restart(ctx context.Context) error {
	s, err := openService()
	if err != nil {
		return err
	}
	defer s.Close()
	if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
		return fmt.Errorf("stop %s: %w", sunshineService, err)
	}
	for {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == svc.Stopped {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s did not stop: %w", sunshineService, ctx.Err())
		case <-time.After(300 * time.Millisecond):
		}
	}
	if err := s.Start(); err != nil {
		return fmt.Errorf("start %s: %w", sunshineService, err)
	}
	return nil
}
