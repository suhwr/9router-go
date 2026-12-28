package config

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type composeService struct {
	Image       string    `yaml:"image"`
	Build       any       `yaml:"build"`
	Ports       []string  `yaml:"ports"`
	Volumes     []string  `yaml:"volumes"`
	CapDrop     []string  `yaml:"cap_drop"`
	SecurityOpt []string  `yaml:"security_opt"`
	ReadOnly    bool      `yaml:"read_only"`
	Environment yaml.Node `yaml:"environment"`
}

func (s composeService) env(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	if s.Environment.Kind == yaml.MappingNode {
		if err := s.Environment.Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	var list []string
	if err := s.Environment.Decode(&list); err != nil {
		t.Fatal(err)
	}
	for _, entry := range list {
		name, value, _ := strings.Cut(entry, "=")
		out[name] = value
	}
	return out
}

// Someone who only runs `docker compose up` gets exactly what these files say.
func TestComposeFilesAreSafeAsShipped(t *testing.T) {
	for file, gateway := range map[string]string{"../../docker-compose.yml": "9router-go", "../../deploy/docker-compose.yml": "router"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var compose struct {
			Services map[string]composeService `yaml:"services"`
		}
		if err := yaml.Unmarshal(raw, &compose); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		for name, service := range compose.Services {
			if service.Build == nil && !strings.Contains(service.Image, "@sha256:") {
				t.Errorf("%s: %s runs whatever %q points to today", file, name, service.Image)
			}
			for _, port := range service.Ports {
				if !strings.HasPrefix(port, "127.0.0.1:") {
					t.Errorf("%s: %s opens %s to the network", file, name, port)
				}
			}
		}
		service := compose.Services[gateway]
		env := service.env(t)
		if !strings.HasPrefix(env["ROUTER_MASTER_KEY"], "${ROUTER_MASTER_KEY:?") {
			t.Errorf("%s: without ROUTER_MASTER_KEY the key is stored next to the data it protects", file)
		}
		dataDir := env["DATA_DIR"]
		if dataDir == "" || !slices.ContainsFunc(service.Volumes, func(v string) bool { return strings.HasSuffix(v, ":"+dataDir) }) {
			t.Errorf("%s: DATA_DIR %q is not on a volume, so sessions and settings vanish with the container", file, dataDir)
		}
		if !slices.Contains(service.CapDrop, "ALL") || !slices.Contains(service.SecurityOpt, "no-new-privileges:true") || !service.ReadOnly {
			t.Errorf("%s: the gateway container is not locked down", file)
		}
	}
}

func TestDockerfileBasesArePinned(t *testing.T) {
	raw, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`(?m)^FROM (?:--platform=\S+ )?(\S+)`).FindAllStringSubmatch(string(raw), -1) {
		// The Go image follows the exact toolchain version in go.mod, and the
		// toolchain is checked against go.sum's database.
		if !strings.Contains(m[1], "@sha256:") && !strings.HasPrefix(m[1], "golang:${GO_VERSION}") {
			t.Errorf("%s can change without a commit", m[1])
		}
	}
}

func TestExampleEnvFilesHoldNoUsableSecret(t *testing.T) {
	for _, file := range []string{"../../.env.example", "../../deploy/.env.example"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			name, value, ok := strings.Cut(strings.TrimSpace(line), "=")
			if ok && !strings.HasPrefix(name, "#") && value != "" && regexp.MustCompile(`SECRET|PASSWORD|KEY|TOKEN`).MatchString(name) {
				t.Errorf("%s: %s has a value everybody knows", file, name)
			}
		}
	}
}
