package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const serviceName = "cmproxyHosts"

func platformStartup() {
	if len(os.Args) != 2 {
		return
	}
	var err error
	switch os.Args[1] {
	case "--hosts-service":
		err = svc.Run(serviceName, hostsService{})
	case "--install-service":
		err = installService()
	case "--uninstall-service":
		err = uninstallService()
	default:
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func installService() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if hostsCLI(false) != 0 {
		return errors.New("initial hosts cleanup failed")
	}
	s, err := m.CreateService(serviceName, exe, mgr.Config{DisplayName: "cmproxy Hosts", StartType: mgr.StartManual}, "--hosts-service")
	if err != nil {
		return err
	}
	defer s.Close()
	// Interactive users can query, start and stop, never reconfigure the service.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;LCRPWP;;;IU)")
	if err == nil {
		acl, _, e := sd.DACL()
		err = e
		if e == nil {
			err = windows.SetSecurityInfo(s.Handle, windows.SE_SERVICE, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
		}
	}
	if err != nil {
		_ = s.Delete()
	}
	return err
}

func uninstallService() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer s.Close()
	if err = transition(s, false); err != nil {
		return err
	}
	if hostsCLI(false) != 0 {
		return errors.New("hosts cleanup failed")
	}
	return s.Delete()
}

// Fall back to the portable UAC workflow only when no service is installed.
func serviceHosts(add bool) (bool, error) {
	exe, err := os.Executable()
	if err != nil {
		return true, err
	}
	if !strings.EqualFold(exe, filepath.Join(os.Getenv("ProgramFiles"), "cmproxy", "cmproxy.exe")) {
		return false, nil
	}
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return true, err
	}
	defer windows.CloseServiceHandle(scm)
	h, err := windows.OpenService(scm, windows.StringToUTF16Ptr(serviceName), windows.SERVICE_START|windows.SERVICE_STOP|windows.SERVICE_QUERY_STATUS)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	s := &mgr.Service{Name: serviceName, Handle: h}
	defer s.Close()
	if err = transition(s, add); err != nil {
		return true, err
	}
	present, err := hostsState()
	if err == nil && present != add {
		err = errors.New("hosts change not confirmed")
	}
	return true, err
}

func transition(s *mgr.Service, add bool) error {
	deadline := time.Now().Add(30 * time.Second)
	requested := false
	for time.Now().Before(deadline) {
		st, err := s.Query()
		if err != nil {
			return err
		}
		switch st.State {
		case svc.Stopped:
			if !add {
				return nil
			}
			if requested {
				return errors.New("hosts service failed to start")
			}
			if err = s.Start(strconv.Itoa(os.Getpid())); err != nil {
				return err
			}
			requested = true
		case svc.Running:
			if add {
				return nil
			}
			if !requested {
				if _, err = s.Control(svc.Stop); err != nil {
					return err
				}
				requested = true
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("hosts service timeout")
}

type hostsService struct{}

func (hostsService) Execute(args []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	if len(args) != 2 {
		return true, 1
	}
	pid, err := strconv.ParseUint(args[1], 10, 32)
	if err != nil {
		return true, 2
	}
	proc, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return true, 3
	}
	defer windows.CloseHandle(proc)
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	exe, err := os.Executable()
	if err != nil || windows.QueryFullProcessImageName(proc, 0, &buf[0], &size) != nil || !strings.EqualFold(exe, windows.UTF16ToString(buf[:size])) {
		return true, 4
	}
	if hostsCLI(true) != 0 {
		return true, 5
	}
	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- running
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
loop:
	for {
		select {
		case req, ok := <-requests:
			if !ok || req.Cmd == svc.Stop || req.Cmd == svc.Shutdown {
				break loop
			}
			if req.Cmd == svc.Interrogate {
				status <- running
			}
		case <-ticker.C:
			result, err := windows.WaitForSingleObject(proc, 0)
			if err != nil || result == windows.WAIT_OBJECT_0 {
				break loop
			}
		}
	}
	status <- svc.Status{State: svc.StopPending}
	if hostsCLI(false) != 0 {
		return true, 6
	}
	return false, 0
}
