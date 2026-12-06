package run

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// defaultResolveTimeout limits a lookup by getent when the dialer has no
// timeout
const defaultResolveTimeout = 10 * time.Second

// dialHost connects to addr like dialer.DialContext. If the name can't be
// resolved, it asks the system's own resolver through getent and dials what it
// finds.
//
// sake is built without cgo, so Go resolves names itself: with the DNS servers
// of /etc/resolv.conf, and not the sources of /etc/nsswitch.conf. A name that
// only an NSS module knows, like those of libvirt VMs, systemd-machined
// containers or mDNS (.local), resolves for ping and ssh but not for sake.
func dialHost(ctx context.Context, dialer *net.Dialer, network, addr string) (net.Conn, error) {
	conn, err := dialer.DialContext(ctx, network, addr)
	if err == nil {
		return conn, nil
	}

	var dnsErr *net.DNSError
	if !errors.As(err, &dnsErr) || ctx.Err() != nil {
		return nil, err
	}
	host, port, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		return nil, err
	}
	timeout := dialer.Timeout
	if timeout <= 0 {
		timeout = defaultResolveTimeout
	}
	addrs := getentLookup(ctx, host, timeout)
	if len(addrs) == 0 {
		// What the user would see without the fallback
		return nil, err
	}

	var dialErr error
	for _, a := range addrs {
		conn, dialErr = dialer.DialContext(ctx, network, net.JoinHostPort(a, port))
		if dialErr == nil {
			return conn, nil
		}
	}
	return nil, dialErr
}

// getentLookup returns the addresses getent finds for host, in its order, or
// none if it isn't there or finds none
func getentLookup(ctx context.Context, host string, timeout time.Duration) []string {
	// Not on Windows, and not a name that getent would read as an option or
	// that isn't one
	if runtime.GOOS == "windows" || host == "" || strings.HasPrefix(host, "-") || strings.ContainsAny(host, " \t\r\n\x00/") {
		return nil
	}
	path, err := exec.LookPath("getent")
	if err != nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "ahosts", host)
	// A getent that leaves a helper holding its output doesn't keep Output
	// from returning past the timeout
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parseGetentHosts(string(out))
}

// parseGetentHosts returns the addresses in the output of getent ahosts, one
// for each line like "192.168.122.244 STREAM host1vm", without repeats
func parseGetentHosts(out string) []string {
	var addrs []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		ip := net.ParseIP(strings.SplitN(fields[0], "%", 2)[0])
		if ip == nil || seen[fields[0]] {
			continue
		}
		seen[fields[0]] = true
		addrs = append(addrs, fields[0])
	}
	return addrs
}
