package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/runtime"
)

// writeFile creates a file under t.TempDir and returns its path.
func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// env builds a getenv func over a map.
func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// minimalYAML satisfies the two required keys so tests can focus on one thing at a time.
const minimalYAML = `
server:
  external_url: https://valmin.example
data:
  host_root: /srv/valmin
`

// listenYAML is minimalYAML with server.listen set, written out in full rather than
// concatenated so the key lands under server rather than data.
const listenYAML = `
server:
  external_url: https://valmin.example
  listen: ":9000"
data:
  host_root: /srv/valmin
`

const relativeHostRootYAML = `
server:
  external_url: https://valmin.example
data:
  host_root: srv/valmin
`

func loadWith(t *testing.T, yaml string, vars map[string]string, args ...string) (*Config, error) {
	t.Helper()
	path := writeFile(t, "config.yaml", yaml)
	if vars == nil {
		vars = map[string]string{}
	}
	vars["VALMIN_CONFIG"] = path
	return Load(args, env(vars))
}

// TestPrecedence covers 10 §1: flag beats env, env beats file, file beats default.
func TestPrecedence(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		vars map[string]string
		args []string
		want string
	}{
		{
			name: "built-in default",
			yaml: minimalYAML,
			want: ":8080",
		},
		{
			name: "file beats default",
			yaml: listenYAML,
			want: ":9000",
		},
		{
			name: "env beats file",
			yaml: listenYAML,
			vars: map[string]string{"VALMIN_SERVER_LISTEN": ":9100"},
			want: ":9100",
		},
		{
			name: "flag beats env",
			yaml: listenYAML,
			vars: map[string]string{"VALMIN_SERVER_LISTEN": ":9100"},
			args: []string{"--server.listen", ":9200"},
			want: ":9200",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := loadWith(t, tt.yaml, tt.vars, tt.args...)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Server.Listen != tt.want {
				t.Errorf("server.listen = %q, want %q", cfg.Server.Listen, tt.want)
			}
		})
	}
}

// TestRequiredKeys covers the two keys 10 §1.1 marks required.
func TestRequiredKeys(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name:    "missing host_root",
			yaml:    "server:\n  external_url: https://valmin.example\n",
			wantErr: "data.host_root is required",
		},
		{
			name:    "missing external_url",
			yaml:    "data:\n  host_root: /srv/valmin\n",
			wantErr: "server.external_url is required",
		},
		{
			name:    "relative host_root",
			yaml:    relativeHostRootYAML,
			wantErr: "must be an absolute path",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadWith(t, tt.yaml, nil)
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// TestSecretsInConfigFileAreRefused covers 10 §1.1: refused, not warned about.
func TestSecretsInConfigFileAreRefused(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name:    "master key env var in the file",
			yaml:    minimalYAML + "\nVALMIN_MASTER_KEY: aGVsbG8gd29ybGQ=\n",
			wantErr: "VALMIN_MASTER_KEY",
		},
		{
			name: "dsn with a keyword password",
			yaml: minimalYAML + "\ndb:\n  driver: postgres\n" +
				"  dsn: host=db user=valmin password=hunter2 dbname=valmin\n",
			wantErr: "db.dsn carries a password",
		},
		{
			name: "dsn with a url password",
			yaml: minimalYAML + "\ndb:\n  driver: postgres\n" +
				"  dsn: postgres://valmin:hunter2@db:5432/valmin\n",
			wantErr: "db.dsn carries a password",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadWith(t, tt.yaml, nil)
			if err == nil {
				t.Fatal("Load succeeded, want a refusal")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %v, want it to name %q", err, tt.wantErr)
			}
		})
	}
}

// TestFileSuffix covers the _FILE convention that makes Docker and Podman secrets work
// without an entrypoint shim (10 §1.1).
func TestFileSuffix(t *testing.T) {
	secret := writeFile(t, "dsn", "postgres://valmin@db:5432/valmin\n")

	t.Run("resolves to the file contents", func(t *testing.T) {
		cfg, err := loadWith(t, minimalYAML, map[string]string{"VALMIN_DB_DSN_FILE": secret})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if want := "postgres://valmin@db:5432/valmin"; cfg.DB.DSN != want {
			t.Errorf("db.dsn = %q, want %q (trailing newline trimmed)", cfg.DB.DSN, want)
		}
	})

	t.Run("both forms set is an error", func(t *testing.T) {
		_, err := loadWith(t, minimalYAML, map[string]string{
			"VALMIN_DB_DSN":      "file:/tmp/x.db",
			"VALMIN_DB_DSN_FILE": secret,
		})
		if err == nil || !strings.Contains(err.Error(), "both set") {
			t.Errorf("error = %v, want a both-set refusal", err)
		}
	})
}

// TestStopTimeoutFloor covers INVARIANTS B1 / ADR-008. The measured 3-5 s stop is
// shutdown overhead, not flush time, and does not license lowering the floor.
func TestStopTimeoutFloor(t *testing.T) {
	t.Run("below the floor is refused", func(t *testing.T) {
		_, err := loadWith(t, minimalYAML, map[string]string{"VALMIN_GAME_STOP_TIMEOUT": "30s"})
		if err == nil || !strings.Contains(err.Error(), "floor is 2m0s") {
			t.Errorf("error = %v, want a stop-timeout floor refusal", err)
		}
	})

	t.Run("at the floor is accepted", func(t *testing.T) {
		cfg, err := loadWith(t, minimalYAML, map[string]string{"VALMIN_GAME_STOP_TIMEOUT": "120s"})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.Game.StopTimeout.Std() != MinStopTimeout {
			t.Errorf("game.stop_timeout = %s, want %s", cfg.Game.StopTimeout, MinStopTimeout)
		}
	})
}

// A name Docker would refuse is refused here instead, where the operator can still read the
// reason.
func TestGameNetworkValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   string
		refused bool
	}{
		{name: "default", value: DefaultGameNetwork},
		{name: "leading dash", value: "-games", refused: true},
		{name: "slash", value: "valmin/games", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadWith(t, minimalYAML, map[string]string{"VALMIN_GAME_NETWORK": tc.value})
			switch {
			case tc.refused:
				if err == nil || !strings.Contains(err.Error(), "game.network") {
					t.Errorf("error = %v, want a game.network refusal", err)
				}
			case err != nil:
				t.Fatalf("Load: %v", err)
			case cfg.Game.Network != tc.value:
				t.Errorf("game.network = %q, want %q", cfg.Game.Network, tc.value)
			}
		})
	}
}

// An explicitly empty game.network is legal: it leaves containers on Docker's default bridge
// and skips the reachability check.
func TestGameNetworkCanBeEmptied(t *testing.T) {
	cfg, err := loadWith(t, minimalYAML+"game:\n  network: \"\"\n", nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Game.Network != "" {
		t.Errorf("game.network = %q, want it emptied", cfg.Game.Network)
	}
}

// The public IP lookup must be an absolute http or https URL, and may be emptied to turn it off.
func TestGamePublicIPURLValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   string
		refused bool
	}{
		{name: "default", value: "https://api.ipify.org"},
		{name: "plain http", value: "http://ip.internal/"},
		{name: "relative", value: "ip.example.com", refused: true},
		{name: "other scheme", value: "ftp://ip.example.com", refused: true},
		{name: "no host", value: "https://", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadWith(t, minimalYAML, map[string]string{"VALMIN_GAME_PUBLIC_IP_URL": tc.value})
			switch {
			case tc.refused:
				if err == nil || !strings.Contains(err.Error(), "game.public_ip_url") {
					t.Errorf("error = %v, want a game.public_ip_url refusal", err)
				}
			case err != nil:
				t.Fatalf("Load: %v", err)
			case cfg.Game.PublicIPURL != tc.value:
				t.Errorf("game.public_ip_url = %q, want %q", cfg.Game.PublicIPURL, tc.value)
			}
		})
	}
}

// The LAN probe address is an IPv4 address and a port, and nothing a shell could read as more.
func TestGameLANProbeAddressValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   string
		refused bool
	}{
		{name: "router", value: "192.168.1.1:80"},
		{name: "empty turns it off", value: ""},
		{name: "no port", value: "192.168.1.1", refused: true},
		{name: "port zero", value: "192.168.1.1:0", refused: true},
		{name: "loopback", value: "127.0.0.1:80", refused: true},
		{name: "unspecified", value: "0.0.0.0:80", refused: true},
		{name: "hostname", value: "router.lan:80", refused: true},
		{name: "ipv6", value: "[fd00::1]:80", refused: true},
		{name: "shell text", value: "192.168.1.1:80;id", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadWith(t, minimalYAML, map[string]string{"VALMIN_GAME_LAN_PROBE_ADDRESS": tc.value})
			switch {
			case tc.refused:
				if err == nil || !strings.Contains(err.Error(), "game.lan_probe_address") {
					t.Errorf("error = %v, want a game.lan_probe_address refusal", err)
				}
			case err != nil:
				t.Fatalf("Load: %v", err)
			case cfg.Game.LANProbeAddress != tc.value:
				t.Errorf("game.lan_probe_address = %q, want %q", cfg.Game.LANProbeAddress, tc.value)
			}
		})
	}
}

// A runtime needs resolvers, and each resolver is an address a game server can reach.
func TestGameRuntimeAndDNSValidation(t *testing.T) {
	for _, tc := range []struct {
		name, runtime, dns string
		refusal            string
		wantDNS            []string
	}{
		{name: "neither"},
		{name: "gvisor", runtime: "runsc", dns: "1.1.1.1, 9.9.9.9", wantDNS: []string{"1.1.1.1", "9.9.9.9"}},
		{name: "kata runtime type", runtime: "io.containerd.kata.v2", dns: "192.168.1.1", wantDNS: []string{"192.168.1.1"}},
		{name: "dns alone", dns: "fd00::1", wantDNS: []string{"fd00::1"}},
		{name: "runtime without dns", runtime: "runsc", refusal: "game.dns is empty"},
		{name: "runc by name", runtime: "runc", dns: "1.1.1.1", refusal: "leave it empty"},
		{name: "not a runtime name", runtime: "run sc", dns: "1.1.1.1", refusal: "not a Docker runtime name"},
		{name: "hostname resolver", runtime: "runsc", dns: "dns.example.com", refusal: "game.dns entry"},
		{name: "loopback resolver", runtime: "runsc", dns: "127.0.0.11", refusal: "game.dns entry"},
		{name: "too many", runtime: "runsc", dns: "1.1.1.1,1.0.0.1,9.9.9.9,8.8.8.8", refusal: "reads only 3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadWith(t, minimalYAML, map[string]string{
				"VALMIN_GAME_RUNTIME": tc.runtime, "VALMIN_GAME_DNS": tc.dns,
			})
			switch {
			case tc.refusal != "":
				if err == nil || !strings.Contains(err.Error(), tc.refusal) {
					t.Errorf("error = %v, want one containing %q", err, tc.refusal)
				}
			case err != nil:
				t.Fatalf("Load: %v", err)
			case cfg.Game.Runtime != tc.runtime || !slices.Equal(cfg.Game.DNS, tc.wantDNS):
				t.Errorf("game.runtime, game.dns = %q, %q, want %q, %q",
					cfg.Game.Runtime, cfg.Game.DNS, tc.runtime, tc.wantDNS)
			}
		})
	}
}

// The resolv.conf lists game.dns in order, and is mounted read-only over the container's own.
func TestWriteGameResolv(t *testing.T) {
	root := t.TempDir()
	cfg := &Config{Data: Data{Root: root, HostRoot: "/host/valmin"}, Game: Game{DNS: []string{"1.1.1.1", "fd00::1"}}}
	if err := WriteGameResolv(cfg); err != nil {
		t.Fatalf("WriteGameResolv: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(root, GameResolvFile))
	if err != nil {
		t.Fatal(err)
	}
	var servers []string
	for line := range strings.Lines(string(raw)) {
		if addr, ok := strings.CutPrefix(strings.TrimSpace(line), "nameserver "); ok {
			servers = append(servers, addr)
		}
	}
	if !slices.Equal(servers, cfg.Game.DNS) {
		t.Errorf("nameservers = %q, want %q", servers, cfg.Game.DNS)
	}
	want := []runtime.Bind{
		{HostPath: "/host/valmin/" + GameResolvFile, ContainerPath: "/etc/resolv.conf", ReadOnly: true},
	}
	if got := cfg.GameResolvBinds(); !slices.Equal(got, want) {
		t.Errorf("GameResolvBinds() = %+v, want %+v", got, want)
	}
}

// Without game.dns nothing is written and nothing mounted, so containers keep Docker's DNS.
func TestWriteGameResolvWithoutDNS(t *testing.T) {
	root := t.TempDir()
	cfg := &Config{Data: Data{Root: root, HostRoot: root}}
	if err := WriteGameResolv(cfg); err != nil {
		t.Fatalf("WriteGameResolv: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, GameResolvFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stat %s = %v, want it absent", GameResolvFile, err)
	}
	if got := cfg.GameResolvBinds(); got != nil {
		t.Errorf("GameResolvBinds() = %+v, want none", got)
	}
}

// An explicitly empty game.public_ip_url is legal: it turns the public IP lookup off.
func TestGamePublicIPURLCanBeEmptied(t *testing.T) {
	cfg, err := loadWith(t, minimalYAML+"game:\n  public_ip_url: \"\"\n", nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Game.PublicIPURL != "" {
		t.Errorf("game.public_ip_url = %q, want it emptied", cfg.Game.PublicIPURL)
	}
}

// TestEveryKeyHasAnEnvName is the structural half of 10 §1's "every key has an env
// equivalent". Deriving the name rather than tabulating it is what keeps this true.
func TestEveryKeyHasAnEnvName(t *testing.T) {
	cfg := Defaults()
	seen := map[string]string{}

	got := fields(&cfg)
	if len(got) < 25 {
		t.Errorf("walked %d leaf keys, expected the whole 10 §1.1 table", len(got))
	}
	for _, f := range got {
		if !strings.HasPrefix(f.env, envPrefix) {
			t.Errorf("%s: env name %q lacks the %s prefix", f.path, f.env, envPrefix)
		}
		if prev, dup := seen[f.env]; dup {
			t.Errorf("%s and %s both map to %s", prev, f.path, f.env)
		}
		seen[f.env] = f.path
	}

	// The mapping rule of 10 §1: server.listen -> VALMIN_SERVER_LISTEN.
	if seen["VALMIN_SERVER_LISTEN"] != "server.listen" {
		t.Errorf("VALMIN_SERVER_LISTEN maps to %q, want server.listen", seen["VALMIN_SERVER_LISTEN"])
	}
	if seen["VALMIN_DATA_HOST_ROOT"] != "data.host_root" {
		t.Errorf("VALMIN_DATA_HOST_ROOT maps to %q, want data.host_root", seen["VALMIN_DATA_HOST_ROOT"])
	}
}

// TestParseDuration covers the day suffix, which time.ParseDuration has no unit for but
// 10 §1.1 uses for auth.session_absolute_ttl.
func TestParseDuration(t *testing.T) {
	tests := []struct {
		in      string
		want    time.Duration
		wantErr bool
	}{
		{in: "30s", want: 30 * time.Second},
		{in: "168h", want: 168 * time.Hour},
		{in: "30d", want: 30 * 24 * time.Hour},
		{in: "1d", want: 24 * time.Hour},
		{in: "1h30m", want: 90 * time.Minute},
		{in: "banana", wantErr: true},
		{in: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseDuration(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseDuration(%q) = %s, want an error", tt.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseDuration(%q): %v", tt.in, err)
			}
			if got.Std() != tt.want {
				t.Errorf("ParseDuration(%q) = %s, want %s", tt.in, got, tt.want)
			}
		})
	}
}

// TestDerivedDefaults covers the two defaults that reference data.root and therefore
// cannot be resolved until the whole precedence chain has run (10 §1.1).
func TestDerivedDefaults(t *testing.T) {
	cfg, err := loadWith(t, minimalYAML, map[string]string{"VALMIN_DATA_ROOT": "/data/valmin"})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := "file:/data/valmin/panel.db"; cfg.DB.DSN != want {
		t.Errorf("db.dsn = %q, want %q", cfg.DB.DSN, want)
	}
	if want := "/data/valmin/secret.key"; cfg.Secrets.MasterKeyFile != want {
		t.Errorf("secrets.master_key_file = %q, want %q", cfg.Secrets.MasterKeyFile, want)
	}
}

// TestMissingConfigFile distinguishes an absent default path, which is fine because the
// shipped deployment speaks env, from an explicitly named file that is not there.
func TestMissingConfigFile(t *testing.T) {
	t.Run("absent default path is not an error", func(t *testing.T) {
		_, err := Load(nil, env(map[string]string{
			"VALMIN_SERVER_EXTERNAL_URL": "https://valmin.example",
			"VALMIN_DATA_HOST_ROOT":      "/srv/valmin",
		}))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
	})

	t.Run("explicit missing file is an error", func(t *testing.T) {
		_, err := Load([]string{"--config", "/nonexistent/valmin.yaml"}, env(nil))
		if err == nil || !strings.Contains(err.Error(), "/nonexistent/valmin.yaml") {
			t.Errorf("error = %v, want it to name the missing file", err)
		}
	})
}

// TestTrustedProxiesValidation covers 10 §5: the list is CIDR prefixes and empty by
// default, so a malformed entry must not silently disable the check.
func TestTrustedProxiesValidation(t *testing.T) {
	t.Run("empty by default", func(t *testing.T) {
		cfg, err := loadWith(t, minimalYAML, nil)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.Server.TrustedProxies) != 0 {
			t.Errorf("server.trusted_proxies = %v, want empty (ADR-025)", cfg.Server.TrustedProxies)
		}
	})

	t.Run("malformed CIDR is refused", func(t *testing.T) {
		_, err := loadWith(t, minimalYAML, map[string]string{
			"VALMIN_SERVER_TRUSTED_PROXIES": "10.0.0.0/8,not-a-cidr",
		})
		if err == nil || !strings.Contains(err.Error(), "not a CIDR prefix") {
			t.Errorf("error = %v, want a CIDR refusal", err)
		}
	})

	t.Run("comma-separated list parses", func(t *testing.T) {
		cfg, err := loadWith(t, minimalYAML, map[string]string{
			"VALMIN_SERVER_TRUSTED_PROXIES": "10.0.0.0/8, 172.16.0.0/12",
		})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.Server.TrustedProxies) != 2 {
			t.Errorf("server.trusted_proxies = %v, want two entries", cfg.Server.TrustedProxies)
		}
	})
}

// TestProxyAuthValidation covers the proxy sign-in settings: the header needs trusted proxies
// and a plain name, and the logout URL must be absolute.
func TestProxyAuthValidation(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{"off by default", nil, ""},
		{"header with trusted proxies", map[string]string{
			"VALMIN_SERVER_PROXY_AUTH_HEADER": "Remote-User",
			"VALMIN_SERVER_TRUSTED_PROXIES":   "10.89.13.2/32",
		}, ""},
		{"header without trusted proxies", map[string]string{
			"VALMIN_SERVER_PROXY_AUTH_HEADER": "Remote-User",
		}, "needs server.trusted_proxies"},
		{"malformed header", map[string]string{
			"VALMIN_SERVER_PROXY_AUTH_HEADER": "Remote User:",
			"VALMIN_SERVER_TRUSTED_PROXIES":   "10.89.13.2/32",
		}, "not a header name"},
		{"absolute logout URL", map[string]string{
			"VALMIN_SERVER_PROXY_LOGOUT_URL": "https://auth.example.com/logout",
		}, ""},
		{"relative logout URL", map[string]string{
			"VALMIN_SERVER_PROXY_LOGOUT_URL": "/logout",
		}, "not an absolute http or https URL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadWith(t, minimalYAML, tt.env)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("Load: %v, want no error", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("Load error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// TestReleaseCheckIsOnUntilTurnedOff asserts the panel looks for a newer Valmin by default and
// that the environment variable the deployment files set turns it off.
func TestReleaseCheckIsOnUntilTurnedOff(t *testing.T) {
	for value, want := range map[string]bool{"": true, "true": true, "false": false} {
		cfg := Defaults()
		getenv := func(name string) string {
			if name == "VALMIN_SERVER_RELEASE_CHECK" {
				return value
			}
			return ""
		}
		if err := applyEnv(&cfg, getenv); err != nil {
			t.Fatal(err)
		}
		if cfg.Server.ReleaseCheck != want {
			t.Errorf(
				"VALMIN_SERVER_RELEASE_CHECK=%q: release_check = %v, want %v",
				value,
				cfg.Server.ReleaseCheck,
				want,
			)
		}
	}
}

// TestDefaultsEnableHexium asserts the second mod registry ships enabled, pointed at the
// host 03 §6.1 records.
func TestDefaultsEnableHexium(t *testing.T) {
	d := Defaults()
	if !d.Hexium.Enabled {
		t.Error("hexium.enabled defaults to false, want true")
	}
	if d.Hexium.BaseURL != "https://valheim.hexium.gg" {
		t.Errorf("hexium.base_url = %q", d.Hexium.BaseURL)
	}
}

// TestValidateRegistries asserts an unreachable base URL is a startup error rather than a
// job that fails every sync interval in silence.
func TestValidateRegistries(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr string
	}{
		{"defaults", func(*Config) {}, ""},
		{
			"relative hexium url",
			func(c *Config) { c.Hexium.BaseURL = "valheim.hexium.gg" },
			"hexium.base_url",
		},
		{
			"empty hexium url",
			func(c *Config) { c.Hexium.BaseURL = "" },
			"hexium.base_url",
		},
		{
			"disabled hexium is not validated",
			func(c *Config) { c.Hexium.Enabled, c.Hexium.BaseURL = false, "" },
			"",
		},
		{
			"relative thunderstore url",
			func(c *Config) { c.Thunderstore.BaseURL = "/c/valheim" },
			"thunderstore.base_url",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Defaults()
			tt.mutate(&cfg)
			errs := validateRegistries(&cfg)
			switch {
			case tt.wantErr == "" && len(errs) > 0:
				t.Fatalf("want no error, got %v", errs)
			case tt.wantErr == "":
			case len(errs) == 0:
				t.Fatalf("want an error naming %s, got none", tt.wantErr)
			default:
				var joined string
				for _, err := range errs {
					joined += err.Error()
				}
				if !strings.Contains(joined, tt.wantErr) {
					t.Fatalf("error %q does not name %s", joined, tt.wantErr)
				}
			}
		})
	}
}

// TestLogPatternsComeFromTheFileOrAsJSON covers Q32's override from both places an operator
// sets it. The environment form is JSON because a regex routinely contains the comma a list
// would split on.
func TestLogPatternsComeFromTheFileOrAsJSON(t *testing.T) {
	base := map[string]string{
		"VALMIN_SERVER_EXTERNAL_URL": "https://valmin.example",
		"VALMIN_DATA_HOST_ROOT":      "/srv/valmin",
	}

	t.Run("file", func(t *testing.T) {
		path := writeFile(t, "config.yaml", "game:\n  log_patterns:\n    ready: 'Game server (connected|up)'\n")
		cfg, err := Load([]string{"--config", path}, env(base))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if got := cfg.Game.LogPatterns["ready"]; got != "Game server (connected|up)" {
			t.Errorf("ready = %q", got)
		}
	})

	t.Run("environment", func(t *testing.T) {
		vars := map[string]string{
			"VALMIN_GAME_LOG_PATTERNS": `{"player_identity":"entry (\\d+): (.*) \\((\\S+), (\\S+)\\)"}`,
		}
		for k, v := range base {
			vars[k] = v
		}
		cfg, err := Load(nil, env(vars))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if got := cfg.Game.LogPatterns["player_identity"]; got != `entry (\d+): (.*) \((\S+), (\S+)\)` {
			t.Errorf("player_identity = %q, want the comma kept", got)
		}
	})

	t.Run("environment that is not JSON", func(t *testing.T) {
		vars := map[string]string{"VALMIN_GAME_LOG_PATTERNS": "ready=Game server connected"}
		for k, v := range base {
			vars[k] = v
		}
		if _, err := Load(nil, env(vars)); err == nil ||
			!strings.Contains(err.Error(), "VALMIN_GAME_LOG_PATTERNS") {
			t.Errorf("error = %v, want it to name the variable", err)
		}
	})
}

// TestExternalURLIsNormalisedToTheBrowserOrigin asserts that server.external_url is rewritten in
// the form browsers send as Origin, and that forms the Origin check could never match are refused.
func TestExternalURLIsNormalisedToTheBrowserOrigin(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"https://valmin.example", "https://valmin.example"},
		{"https://Valmin.Example:443/", "https://valmin.example"},
		{"HTTP://localhost:80", "http://localhost"},
		{"https://valmin.example:8443", "https://valmin.example:8443"},
		{"https://[::1]:443", "https://[::1]"},
		{"https://[::1]:8443", "https://[::1]:8443"},
	}
	for _, tc := range cases {
		cfg, err := loadWith(t, minimalYAML, map[string]string{"VALMIN_SERVER_EXTERNAL_URL": tc.in})
		if err != nil {
			t.Errorf("Load(%q): %v", tc.in, err)
			continue
		}
		if got := cfg.Server.ExternalURL; got != tc.want {
			t.Errorf("Load(%q).Server.ExternalURL = %q, want %q", tc.in, got, tc.want)
		}
	}

	for _, in := range []string{
		"ftp://valmin.example",
		"https://valmin.example/panel",
		"https://valmin.example?x=1",
		"https://user@valmin.example",
	} {
		if _, err := loadWith(t, minimalYAML, map[string]string{"VALMIN_SERVER_EXTERNAL_URL": in}); err == nil {
			t.Errorf("Load(%q) succeeded, want a refusal", in)
		}
	}
}

// TestValidateRefusesValuesThePanelCannotHonour asserts that settings which would delete every
// job, break every login, name an unsupported store, misspell a key or carry a stray argument
// are refused at startup.
func TestValidateRefusesValuesThePanelCannotHonour(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		vars map[string]string
		args []string
	}{
		{"zero job retention", minimalYAML, map[string]string{"VALMIN_JOBS_RETENTION_DAYS": "0"}, nil},
		{"zero idle ttl", minimalYAML, map[string]string{"VALMIN_AUTH_SESSION_IDLE_TTL": "0s"}, nil},
		{"absolute shorter than idle", minimalYAML, map[string]string{
			"VALMIN_AUTH_SESSION_IDLE_TTL": "48h", "VALMIN_AUTH_SESSION_ABSOLUTE_TTL": "24h",
		}, nil},
		{"postgres", minimalYAML, map[string]string{"VALMIN_DB_DRIVER": "postgres"}, nil},
		{"unknown key", minimalYAML + "game:\n  stop_timout: 200s\n", nil, nil},
		{"stray argument", minimalYAML, nil, []string{"amdin", "reset"}},
	}
	for _, tc := range cases {
		if _, err := loadWith(t, tc.yaml, tc.vars, tc.args...); err == nil {
			t.Errorf("%s: Load succeeded, want a refusal", tc.name)
		}
	}
}

// An empty directory Docker left where the file was missing is replaced by the file.
func TestWriteGameResolvReplacesAnEmptyDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, GameResolvFile), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Data: Data{Root: root, HostRoot: root}, Game: Game{DNS: []string{"1.1.1.1"}}}
	if err := WriteGameResolv(cfg); err != nil {
		t.Fatalf("WriteGameResolv: %v", err)
	}
	info, err := os.Stat(filepath.Join(root, GameResolvFile))
	if err != nil || !info.Mode().IsRegular() {
		t.Errorf("stat %s = %v, %v, want a regular file", GameResolvFile, info, err)
	}
}
