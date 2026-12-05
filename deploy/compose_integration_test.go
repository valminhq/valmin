//go:build integration

// Verifies the shipped deployment against the tools that will read it: `docker compose
// config` renders compose.yaml the way the daemon will see it, and Caddy's own adapter
// parses the Caddyfile. Neither needs the stack to be running, and both catch the drift that
// is otherwise invisible until an operator's first boot.
package deploy_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// env is a complete deployment, so `config` resolves every required variable. The values are
// deliberately not the defaults: a placeholder that happens to match one would hide a
// variable the compose file forgot to pass through.
var env = []string{
	"VALMIN_IMAGE=example.invalid/valmind@sha256:" + strings.Repeat("a", 64),
	"VALMIN_GAME_IMAGE=example.invalid/valheim@sha256:" + strings.Repeat("b", 64),
	"VALMIN_HOST_DATA_ROOT=/srv/valmin-elsewhere",
	"VALMIN_DOMAIN=panel.example.invalid",
	"VALMIN_SUBNET_PREFIX=172.30",
}

// rendered is compose.yaml as docker compose resolves it.
type rendered struct {
	Services map[string]struct {
		Image       string            `json:"image"`
		User        string            `json:"user"`
		GroupAdd    []string          `json:"group_add"`
		Environment map[string]string `json:"environment"`
		Ports       []struct {
			Published any `json:"published"`
		} `json:"ports"`
		Volumes []struct {
			Source string `json:"source"`
			Target string `json:"target"`
		} `json:"volumes"`
		Networks map[string]struct {
			IPv4Address string `json:"ipv4_address"`
		} `json:"networks"`
		StopGracePeriod string `json:"stop_grace_period"`
		DependsOn       map[string]struct {
			Condition string `json:"condition"`
		} `json:"depends_on"`
	} `json:"services"`
	// Networks are keyed by the name in the file, which Compose prefixes with the project
	// name unless the entry spells one out. The panel is configured with the spelled-out
	// one, so the two are compared through this.
	Networks map[string]struct {
		Name string `json:"name"`
		IPAM struct {
			Config []struct {
				Subnet string `json:"subnet"`
			} `json:"config"`
		} `json:"ipam"`
	} `json:"networks"`
}

// config renders compose.yaml with the complete deployment plus extra, whose entries win.
func config(t *testing.T, extra ...string) rendered {
	t.Helper()
	cmd := exec.Command("docker", "compose", "-f", "compose.yaml", "config", "--format", "json")
	cmd.Env = append(append(os.Environ(), env...), extra...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("docker compose config: %v\n%s", err, out)
	}
	var got rendered
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("parse rendered compose file: %v", err)
	}
	return got
}

// TestThePanelCannotReachTheSocketItself guards ADR-170 and A3. The panel drives Docker
// through the proxy, so the socket is in a container the panel has no path to: no bind mount
// and no group that could open one.
func TestThePanelCannotReachTheSocketItself(t *testing.T) {
	svc := config(t).Services
	panel := svc["valmind"]
	if panel.User != "10000:10000" {
		t.Errorf("user = %q, want 10000:10000", panel.User)
	}
	if len(panel.GroupAdd) != 0 {
		t.Errorf("group_add = %v; the panel needs no socket group once it talks to the proxy", panel.GroupAdd)
	}
	for _, v := range panel.Volumes {
		if strings.Contains(v.Source, "docker.sock") {
			t.Errorf("the panel mounts %s; the proxy exists so that it does not", v.Source)
		}
	}
	if got := panel.Environment["VALMIN_DOCKER_ENDPOINT"]; !strings.HasPrefix(got, "tcp://docker-proxy:") {
		t.Errorf("docker endpoint = %q, want the proxy", got)
	}

	proxy := svc["docker-proxy"]
	var mounted bool
	for _, v := range proxy.Volumes {
		if strings.Contains(v.Source, "docker.sock") {
			mounted = true
		}
	}
	if !mounted {
		t.Error("the proxy does not mount the socket, so nothing can drive Docker at all")
	}
	if len(proxy.Ports) != 0 {
		t.Errorf("the proxy publishes %v; it is reachable from the panel and nothing else", proxy.Ports)
	}
}

// TestTheProxyGrantsOnlyTheDeclaredSurface guards Q3's answer: the permission set is exactly
// what internal/runtime calls, and internal/runtime/surface_test.go is the other half of that
// claim. Anything switched on here that the panel does not use is surface bought for nothing.
func TestTheProxyGrantsOnlyTheDeclaredSurface(t *testing.T) {
	granted := config(t).Services["docker-proxy"].Environment
	want := map[string]string{"CONTAINERS": "1", "IMAGES": "1", "POST": "1", "PING": "1", "VERSION": "1"}

	for key, value := range granted {
		if value != "1" {
			continue
		}
		if _, ok := want[key]; !ok {
			t.Errorf("the proxy grants %s, which the panel never calls", key)
		}
	}
	for key := range want {
		if granted[key] != "1" {
			t.Errorf("the proxy denies %s, which the panel needs on every start", key)
		}
	}
	if granted["EVENTS"] != "0" {
		t.Error("EVENTS is on; it is default-on in this image and describes containers that are not the panel's")
	}
}

// TestTheTrustedProxyIsExactlyTheProxy guards D9. A CIDR wider than the proxy's own address
// is a header anyone inside it can spoof past the invite rate limiter, and the two values
// live in different halves of the file, so nothing but a test keeps them in step.
func TestTheTrustedProxyIsExactlyTheProxy(t *testing.T) {
	svc := config(t).Services
	proxy := svc["caddy"].Networks["valmin"].IPv4Address
	if proxy == "" {
		t.Fatal("the proxy has no static address; the trusted-proxy value below cannot be knowable")
	}
	if got := svc["valmind"].Environment["VALMIN_SERVER_TRUSTED_PROXIES"]; got != proxy+"/32" {
		t.Errorf("trusted proxies = %q, want exactly the proxy at %s", got, proxy)
	}
	// Both addresses are static or neither is: Docker hands out the first free address in
	// the subnet, so a dynamic panel takes the proxy's and whichever starts second fails to
	// attach — with "Address already in use", which names neither service.
	if svc["valmind"].Networks["valmin"].IPv4Address == "" {
		t.Error("the panel has no static address; it can take the proxy's on start")
	}
}

// TestThePanelIsOnTheNetworkItNamesForGames guards ADR-190 at the layer that got it wrong: the
// panel dials game containers directly, so a VALMIN_GAME_NETWORK the panel is not attached to
// is every command timing out against a server that is listening.
func TestThePanelIsOnTheNetworkItNamesForGames(t *testing.T) {
	c := config(t)
	named := c.Services["valmind"].Environment["VALMIN_GAME_NETWORK"]
	if named == "" {
		t.Fatal("the panel names no game network, so instances land on the default bridge")
	}

	var attached bool
	for key := range c.Services["valmind"].Networks {
		if c.Networks[key].Name == named {
			attached = true
		}
	}
	if !attached {
		t.Errorf("the panel names %q but is attached to %v", named, c.Services["valmind"].Networks)
	}
	for key := range c.Services["docker-proxy"].Networks {
		if c.Networks[key].Name == named {
			t.Errorf("the proxy is on %q, which game containers share", named)
		}
	}
}

// TestThePanelHoldsTheTopOfTheGameSubnet asserts the panel's address on the game network is
// the last usable one. Docker restarts game containers by itself after a reboot and gives each
// the lowest free address, so any low panel address is taken before Compose starts the panel.
func TestThePanelHoldsTheTopOfTheGameSubnet(t *testing.T) {
	c := config(t)
	named := c.Services["valmind"].Environment["VALMIN_GAME_NETWORK"]
	for key, attach := range c.Services["valmind"].Networks {
		network := c.Networks[key]
		if network.Name != named {
			continue
		}
		if len(network.IPAM.Config) == 0 {
			t.Fatalf("network %q has no subnet", named)
		}
		_, subnet, err := net.ParseCIDR(network.IPAM.Config[0].Subnet)
		if err != nil {
			t.Fatalf("subnet of %q: %v", named, err)
		}
		last := subnet.IP.To4()
		if last == nil {
			t.Fatalf("subnet %s is not IPv4", subnet)
		}
		last = append(net.IP(nil), last...)
		for i := range last {
			last[i] |= ^subnet.Mask[i]
		}
		last[3]--
		if got := net.ParseIP(attach.IPv4Address); !got.Equal(last) {
			t.Errorf("panel address on %q = %q, want the last usable address %s", named, attach.IPv4Address, last)
		}
		return
	}
	t.Fatalf("the panel is not attached to %q", named)
}

// TestThePanelListensOffTheGameNetwork guards the other half of ADR-190: game containers share
// a network with the panel, so the API must not be bound where they can reach it.
func TestThePanelListensOffTheGameNetwork(t *testing.T) {
	c := config(t)
	listen := c.Services["valmind"].Environment["VALMIN_SERVER_LISTEN"]
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		t.Fatalf("listen = %q: %v", listen, err)
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		t.Errorf("listen = %q binds every interface, the game network included", listen)
	case c.Services["valmind"].Networks["valmin"].IPv4Address:
	default:
		t.Errorf("listen = %q is not the panel's address on the proxy's network", listen)
	}
}

// TestEveryAddressFollowsTheSubnetPrefix asserts that every subnet comes from
// VALMIN_SUBNET_PREFIX and every static address lies inside its network's subnet.
func TestEveryAddressFollowsTheSubnetPrefix(t *testing.T) {
	c := config(t)
	for key, network := range c.Networks {
		if len(network.IPAM.Config) == 0 {
			t.Fatalf("network %q has no subnet", key)
		}
		if s := network.IPAM.Config[0].Subnet; !strings.HasPrefix(s, "172.30.") {
			t.Errorf("network %q subnet = %s, want it under VALMIN_SUBNET_PREFIX", key, s)
		}
	}
	for name, svc := range c.Services {
		for key, attach := range svc.Networks {
			if attach.IPv4Address == "" {
				continue
			}
			_, subnet, err := net.ParseCIDR(c.Networks[key].IPAM.Config[0].Subnet)
			if err != nil {
				t.Fatalf("subnet of %q: %v", key, err)
			}
			if !subnet.Contains(net.ParseIP(attach.IPv4Address)) {
				t.Errorf("%s on %q = %s, outside %s", name, key, attach.IPv4Address, subnet)
			}
		}
	}
}

// TestThePanelPublishesNoPort guards 02 §5: the panel speaks plain HTTP and is reachable
// only through the proxy, so nothing but the proxy binds a host port.
func TestThePanelPublishesNoPort(t *testing.T) {
	svc := config(t).Services
	if got := svc["valmind"].Ports; len(got) != 0 {
		t.Errorf("the panel publishes %v; only the proxy may bind a host port", got)
	}
	if len(svc["caddy"].Ports) == 0 {
		t.Error("the proxy publishes nothing, so the panel is unreachable")
	}
}

// TestTheHostPathIsPassedAsTheHostSeesIt guards C22 at the layer that gets it wrong: the
// bind mount's source and the path the panel is told about must be the same host path, since
// a mismatch is a container that starts and generates a brand new world.
func TestTheHostPathIsPassedAsTheHostSeesIt(t *testing.T) {
	panel := config(t).Services["valmind"]
	var mounted string
	for _, v := range panel.Volumes {
		if v.Target == "/srv/valmin" {
			mounted = v.Source
		}
	}
	if mounted != "/srv/valmin-elsewhere" {
		t.Fatalf("data root mounted from %q, want the configured host path", mounted)
	}
	if got := panel.Environment["VALMIN_DATA_HOST_ROOT"]; got != mounted {
		t.Errorf("data.host_root = %q but the mount comes from %q", got, mounted)
	}
	if got := panel.Environment["VALMIN_DATA_ROOT"]; got != "/srv/valmin" {
		t.Errorf("data.root = %q, want the path inside the container", got)
	}
}

// TestTheCaddyfileParses runs Caddy's own adapter. An empty templated value that is a parse
// error — which is how the optional ACME address was first written — takes the whole stack
// down on a restart months later.
func TestTheCaddyfileParses(t *testing.T) {
	out, err := caddyValidate(t)
	if err != nil {
		t.Fatalf("caddy validate: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Valid configuration") {
		t.Errorf("caddy did not report a valid configuration:\n%s", out)
	}
}

// TestTheDNSChallengeReachesTheGlobalOptions sets VALMIN_ACME_DNS on the stock image, which
// has no DNS provider. Caddy refusing the provider by name proves the value arrived as tokens
// in the global options; a missing placeholder validates, and one in a site block fails as an
// unknown directive.
func TestTheDNSChallengeReachesTheGlobalOptions(t *testing.T) {
	out, err := caddyValidate(t, "VALMIN_ACME_DNS=acme_dns duckdns token")
	if err == nil {
		t.Fatalf("caddy accepted a DNS provider the stock image lacks, so VALMIN_ACME_DNS never reached it:\n%s", out)
	}
	if !strings.Contains(out, "module not registered: dns.providers.duckdns") {
		t.Errorf("caddy failed for a reason other than the missing provider:\n%s", out)
	}
}

// caddyValidate runs Caddy's own adapter from the stock image over the shipped Caddyfile, with
// a public domain plus extra environment, and returns its output.
func caddyValidate(t *testing.T, extra ...string) (string, error) {
	t.Helper()
	args := []string{"run", "--rm", "-e", "VALMIN_DOMAIN=panel.example.invalid", "-e", "VALMIN_TLS="}
	for _, kv := range extra {
		args = append(args, "-e", kv)
	}
	args = append(args, "-v", wd(t)+"/Caddyfile:/etc/caddy/Caddyfile:ro", "caddy:2-alpine",
		"caddy", "validate", "--config", "/etc/caddy/Caddyfile")
	out, err := exec.Command("docker", args...).CombinedOutput()
	return string(out), err
}

// TestTheOriginFollowsTheExternalURL asserts the panel's origin is https://VALMIN_DOMAIN, and
// VALMIN_EXTERNAL_URL instead when browsers reach the panel on another port.
func TestTheOriginFollowsTheExternalURL(t *testing.T) {
	const domainOrigin, portOrigin = "https://panel.example.invalid", "https://panel.example.invalid:15732"
	if got := config(t).Services["valmind"].Environment["VALMIN_SERVER_EXTERNAL_URL"]; got != domainOrigin {
		t.Errorf("external URL = %q, want %q from VALMIN_DOMAIN", got, domainOrigin)
	}
	panel := config(t, "VALMIN_EXTERNAL_URL="+portOrigin).Services["valmind"]
	if got := panel.Environment["VALMIN_SERVER_EXTERNAL_URL"]; got != portOrigin {
		t.Errorf("external URL with VALMIN_EXTERNAL_URL=%s = %q, want it unchanged", portOrigin, got)
	}
}

// TestCaddyReceivesTheDNSChallenge asserts compose.yaml passes VALMIN_ACME_DNS to Caddy, whose
// Caddyfile reads it; a variable set only in .env never reaches a container.
func TestCaddyReceivesTheDNSChallenge(t *testing.T) {
	const directive = "acme_dns duckdns token"
	caddy := config(t, "VALMIN_ACME_DNS="+directive).Services["caddy"]
	if got := caddy.Environment["VALMIN_ACME_DNS"]; got != directive {
		t.Errorf("caddy VALMIN_ACME_DNS = %q, want %q", got, directive)
	}
}

func wd(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	return dir
}

// TestThePanelOutlivesItsOwnDrain guards the panel's shutdown against the orchestrator that
// stops it. server.shutdown_grace gives running jobs 60s (10 §1); Compose's own default is
// 10s, which would SIGKILL the panel part-way through and hand every running job to 12 §9's
// recovery instead of letting it finish. The proxy has to still be there while that drain
// runs, which is the same dependency that keeps the startup gate (C22) from racing it.
func TestThePanelOutlivesItsOwnDrain(t *testing.T) {
	panel := config(t).Services["valmind"]

	grace, err := time.ParseDuration(panel.StopGracePeriod)
	if err != nil {
		t.Fatalf("stop_grace_period = %q: %v", panel.StopGracePeriod, err)
	}
	if grace <= 60*time.Second {
		t.Errorf("stop_grace_period = %s, want more than server.shutdown_grace (60s)", grace)
	}

	if _, ok := panel.DependsOn["docker-proxy"]; !ok {
		t.Error("valmind does not depend on docker-proxy; the startup gate would race it")
	}
}

// proxyBackend is a Unix-socket HTTP server standing in for the Docker daemon. Every request
// that reaches it is answered 200, so a 200 from the proxy in front of it proves the proxy
// forwarded — and no real Docker call happened, which is what makes it safe to probe mutating
// endpoints.
func proxyBackend(t *testing.T) (dir string) {
	t.Helper()
	// Not t.TempDir: that nests the directory inside a 0700 parent, which the proxy's own uid
	// cannot traverse, and the symptom is a forwarded request failing at the backend rather
	// than anything naming permissions.
	dir, err := os.MkdirTemp("", "valmin-proxy-grant-")
	if err != nil {
		t.Fatalf("create the staging directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	// The proxy runs as its own uid inside its container and reaches these through a bind.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("open the staging directory to the proxy: %v", err)
	}
	sock := filepath.Join(dir, "docker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen on %s: %v", sock, err)
	}
	if err := os.Chmod(sock, 0o777); err != nil {
		t.Fatalf("open the socket to the proxy: %v", err)
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(
			func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) },
		),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return dir
}

// startProxy runs the shipped proxy image with the shipped proxy environment, in front of a
// mock backend, and returns its host address. Both come from compose.yaml rather than from
// constants here: the claim under test is about the deployment, not about a configuration
// this test invented.
func startProxy(t *testing.T) string {
	t.Helper()
	proxy := config(t).Services["docker-proxy"]
	args := []string{
		"run", "-d", "--rm", "-p", "127.0.0.1::2375",
		"-v", proxyBackend(t) + ":/review:ro", "-e", "SOCKET_PATH=/review/docker.sock",
	}
	for key, value := range proxy.Environment {
		args = append(args, "-e", key+"="+value)
	}
	// Stdout only: an uncached pull writes progress to stderr, which CombinedOutput
	// would fold into the id.
	cmd := exec.Command("docker", append(args, proxy.Image)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("start the proxy: %v\n%s", err, stderr.String())
	}
	id := strings.TrimSpace(string(out))
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", id).Run() })

	port, err := exec.Command("docker", "port", id, "2375/tcp").Output()
	if err != nil {
		t.Fatalf("read the proxy's published port: %v", err)
	}
	addr := strings.TrimSpace(string(port))
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		addr = "127.0.0.1" + addr[i:]
	}
	waitForProxy(t, addr)
	return addr
}

// waitForProxy waits for an HTTP answer, not for a TCP connection. Docker's published port
// accepts a connection as soon as the mapping exists, which is before haproxy is listening
// inside the container: a dial-only probe returns immediately and every request then fails
// with a connection reset, which reads as the proxy denying things it does not deny.
func waitForProxy(t *testing.T, addr string) {
	t.Helper()
	var last error
	for range 100 {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodHead, "http://"+addr+"/_ping", nil)
		if err != nil {
			t.Fatalf("build the readiness request: %v", err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			return
		}
		last = err
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("the proxy never answered on %s: %v", addr, last)
}

// TestTheProxyGrantIsWiderThanTheCaller records what the shipped proxy configuration actually
// forwards, which is not the same question as what the panel calls (that is
// internal/runtime/surface_test.go). It exists because the socket-proxy rehearsal tested only
// GETs inside denied groups, concluded that image pulls were denied, and wrote that into two
// documents and an ADR. They are not denied: POST=1 lifts the method restriction globally and
// IMAGES=1 opens the whole group.
//
// A 200 here means the proxy forwarded to the mock backend, never that Docker did anything.
func TestTheProxyGrantIsWiderThanTheCaller(t *testing.T) {
	addr := startProxy(t)

	for _, tc := range []struct {
		method, path string
		forwarded    bool
		why          string
	}{
		{"GET", "/containers/json", true, "reconciliation lists containers on every pass"},
		{"HEAD", "/_ping", true, "the readiness probe runs for the daemon's whole life"},
		{
			"POST", "/v1.51/images/create?fromImage=example.invalid/x", true,
			"IMAGES=1 plus POST=1 is image mutation, whatever the panel itself calls",
		},
		{"DELETE", "/v1.51/images/example", true, "the same group, the same grant"},
		{
			"POST", "/v1.51/containers/example/exec", true,
			"exec creation is forwarded; only its start is denied, so exec cannot run",
		},
		{"POST", "/v1.51/exec/example/start", false, "exec start is what makes exec useful"},
		{"POST", "/v1.51/build", false, "BUILD is off"},
		{"GET", "/events", false, "EVENTS is off: it describes containers that are not the panel's"},
		{"GET", "/networks", false, "the panel manages no networks"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), tc.method, "http://"+addr+tc.path, nil)
			if err != nil {
				t.Fatalf("build request: %v", err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("%s %s: %v", tc.method, tc.path, err)
			}
			defer func() { _ = resp.Body.Close() }()
			_, _ = io.Copy(io.Discard, resp.Body)

			forwarded := resp.StatusCode == http.StatusOK
			if forwarded != tc.forwarded {
				t.Errorf("%s %s answered %d, forwarded = %v, want %v: %s",
					tc.method, tc.path, resp.StatusCode, forwarded, tc.forwarded, tc.why)
			}
		})
	}
}
