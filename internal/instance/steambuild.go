package instance

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/scanner"
	"time"

	"github.com/valminhq/valmin/internal/mods/fsutil"
)

const steamMetadataLimit = 1 << 20

type steamValue struct {
	text     string
	children map[string]steamValue
}

// PublicBranch is the branch Steam installs when no other is named.
const PublicBranch = "public"

// SteamBranch is one branch Steam lists for the dedicated server.
type SteamBranch struct {
	Name        string `json:"name"`
	BuildID     string `json:"build_id"`
	Description string `json:"description,omitempty"`
	// BuildUpdatedAt is when Steam received the branch's build, which is when the build was
	// uploaded rather than when the branch moved to it. Zero when Steam did not say.
	BuildUpdatedAt time.Time `json:"build_updated_at,omitzero"`
}

// SteamBranches reads every branch an anonymous login can install, public first and the rest
// by name, ignoring SteamCMD's diagnostic preamble. Password branches are not listed to an
// anonymous login, and a listed branch that still asks for one is left out.
func SteamBranches(output string) ([]SteamBranch, error) {
	if len(output) > steamMetadataLimit {
		return nil, fmt.Errorf("steam metadata exceeds %d bytes", steamMetadataLimit)
	}
	offset := 0
	for line := range strings.Lines(output) {
		if strings.TrimSpace(line) == strconv.Quote(AppID) {
			root, err := readSteamRecord(output[offset:], AppID)
			if err != nil {
				return nil, err
			}
			return listedBranches(root.children["depots"].children["branches"].children)
		}
		offset += len(line)
	}
	return nil, fmt.Errorf("steam metadata has no app %s record", AppID)
}

func listedBranches(raw map[string]steamValue) ([]SteamBranch, error) {
	public, err := validSteamBuild(raw[PublicBranch].children["buildid"].text)
	if err != nil {
		return nil, fmt.Errorf("public branch: %w", err)
	}
	out := []SteamBranch{
		{
			Name:           PublicBranch,
			BuildID:        public,
			BuildUpdatedAt: steamTime(raw[PublicBranch].children["timebuildupdated"].text),
		},
	}
	for name, v := range raw {
		if name == PublicBranch || ValidBranchName(name) != nil || v.children["pwdrequired"].text == "1" {
			continue
		}
		id, err := validSteamBuild(v.children["buildid"].text)
		if err != nil {
			continue
		}
		out = append(out, SteamBranch{
			Name: name, BuildID: id, Description: strings.TrimSpace(v.children["description"].text),
			BuildUpdatedAt: steamTime(v.children["timebuildupdated"].text),
		})
	}
	slices.SortFunc(out[1:], func(a, b SteamBranch) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// steamTime reads a Steam Unix timestamp in seconds, zero when it is missing, not positive, or
// past the year 9999, which JSON cannot hold.
func steamTime(text string) time.Time {
	secs, err := strconv.ParseInt(text, 10, 64)
	if err != nil || secs <= 0 {
		return time.Time{}
	}
	if t := time.Unix(secs, 0).UTC(); t.Year() <= 9999 {
		return t
	}
	return time.Time{}
}

// maxBranchArg bounds a branch name or password: both travel as SteamCMD arguments.
const maxBranchArg = 64

// branchNamePattern is a name SteamCMD cannot read as a command or a flag, and that names one
// directory under the build cache.
var branchNamePattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_.-]*$`)

// ValidBranchName accepts a name SteamCMD cannot read as a command or a flag.
func ValidBranchName(name string) error {
	if name == "" || len(name) > maxBranchArg {
		return fmt.Errorf("branch name must be 1 to %d characters", maxBranchArg)
	}
	if !branchNamePattern.MatchString(name) {
		return fmt.Errorf(
			"branch name may hold letters, digits, '_', '.' and '-', and starts with a letter or digit",
		)
	}
	return nil
}

// ValidBranchPassword accepts printable ASCII with no whitespace or quotes that does not
// start like a SteamCMD command or flag.
func ValidBranchPassword(pw string) error {
	if pw == "" || len(pw) > maxBranchArg {
		return fmt.Errorf("branch password must be 1 to %d characters", maxBranchArg)
	}
	if pw[0] == '+' || pw[0] == '-' {
		return fmt.Errorf("branch password cannot start with '+' or '-'")
	}
	for _, r := range pw {
		if r <= ' ' || r > '~' || strings.ContainsRune(`"'\`, r) {
			return fmt.Errorf("branch password must be printable ASCII without spaces or quotes")
		}
	}
	return nil
}

// InstalledBuildID reads the manifest through the instance root without following escaping symlinks.
func InstalledBuildID(dataDir string) (string, error) {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return "", fmt.Errorf("open instance: %w", err)
	}
	defer func() { _ = root.Close() }()
	server, err := root.OpenRoot("server")
	if err != nil {
		return "", fmt.Errorf("open server: %w", err)
	}
	defer func() { _ = server.Close() }()
	return readBuildManifest(server)
}

// ServerBuildID reads a manifest from a server or immutable cache root.
func ServerBuildID(serverDir string) (string, error) {
	data, err := readServerManifest(serverDir)
	if err != nil {
		return "", err
	}
	return ManifestBuildID(data)
}

// ServerBranch reads which branch a server or cache root was installed from.
func ServerBranch(serverDir string) (string, error) {
	data, err := readServerManifest(serverDir)
	if err != nil {
		return "", err
	}
	return ManifestBranch(data)
}

func readServerManifest(serverDir string) (string, error) {
	root, err := os.OpenRoot(serverDir)
	if err != nil {
		return "", fmt.Errorf("open instance root: %w", err)
	}
	defer func() { _ = root.Close() }()
	return readManifestFile(root)
}

func readBuildManifest(root *os.Root) (string, error) {
	data, err := readManifestFile(root)
	if err != nil {
		return "", err
	}
	return ManifestBuildID(data)
}

// readManifestFile reads the manifest of the server or cache directory root. The game server can write there,
// so anything but a regular file is refused.
func readManifestFile(root *os.Root) (string, error) {
	f, _, err := fsutil.OpenRegularIn(root, "steamapps/appmanifest_"+AppID+".acf")
	if err != nil {
		return "", fmt.Errorf("open installed manifest: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, steamMetadataLimit+1))
	if err != nil {
		return "", fmt.Errorf("read installed manifest: %w", err)
	}
	return string(data), nil
}

func ManifestBuildID(data string) (string, error) {
	root, err := readManifest(data)
	if err != nil {
		return "", err
	}
	return validSteamBuild(root.children["buildid"].text)
}

// ManifestBranch is the branch SteamCMD installed, read from the manifest's BetaKey.
func ManifestBranch(data string) (string, error) {
	root, err := readManifest(data)
	if err != nil {
		return "", err
	}
	if key := root.children["UserConfig"].children["BetaKey"].text; key != "" {
		return key, nil
	}
	return PublicBranch, nil
}

func readManifest(data string) (steamValue, error) {
	root, err := readSteamRecord(data, "AppState")
	if err != nil {
		return steamValue{}, err
	}
	if root.children["appid"].text != AppID {
		return steamValue{}, fmt.Errorf("installed manifest is not app %s", AppID)
	}
	return root, nil
}

func validSteamBuild(id string) (string, error) {
	if id == "" || strings.Trim(id, "0123456789") != "" {
		return "", fmt.Errorf("steam build id is missing or invalid")
	}
	if n, err := strconv.ParseUint(id, 10, 64); err != nil || n == 0 {
		return "", fmt.Errorf("steam build id is not a positive integer")
	}
	return id, nil
}

func readSteamRecord(data, name string) (steamValue, error) {
	if len(data) > steamMetadataLimit {
		return steamValue{}, fmt.Errorf("steam metadata exceeds %d bytes", steamMetadataLimit)
	}
	var s scanner.Scanner
	s.Init(strings.NewReader(data))
	s.Mode = scanner.ScanStrings | scanner.ScanComments | scanner.SkipComments
	s.Error = func(_ *scanner.Scanner, _ string) {}
	if s.Scan() != scanner.String || s.TokenText() != strconv.Quote(name) || s.Scan() != '{' {
		return steamValue{}, fmt.Errorf("invalid steam %s record", name)
	}
	children, err := readSteamObject(&s, 0)
	if err != nil {
		return steamValue{}, err
	}
	if s.ErrorCount != 0 {
		return steamValue{}, fmt.Errorf("invalid steam string")
	}
	return steamValue{children: children}, nil
}

func readSteamObject(s *scanner.Scanner, depth int) (map[string]steamValue, error) {
	if depth > 32 {
		return nil, fmt.Errorf("steam metadata nesting exceeds 32")
	}
	values := make(map[string]steamValue)
	for token := s.Scan(); token != '}'; token = s.Scan() {
		if token != scanner.String {
			return nil, fmt.Errorf("expected steam metadata key")
		}
		key, err := strconv.Unquote(s.TokenText())
		if err != nil {
			return nil, fmt.Errorf("decode steam key: %w", err)
		}
		if _, exists := values[key]; exists {
			return nil, fmt.Errorf("duplicate steam metadata key")
		}
		value, err := readSteamValue(s, depth)
		if err != nil {
			return nil, err
		}
		values[key] = value
	}
	return values, nil
}

func readSteamValue(s *scanner.Scanner, depth int) (steamValue, error) {
	switch s.Scan() {
	case scanner.String:
		value, err := strconv.Unquote(s.TokenText())
		if err != nil {
			return steamValue{}, fmt.Errorf("decode steam value: %w", err)
		}
		return steamValue{text: value}, nil
	case '{':
		children, err := readSteamObject(s, depth+1)
		return steamValue{children: children}, err
	default:
		return steamValue{}, fmt.Errorf("expected steam metadata value")
	}
}
