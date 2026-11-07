package deploy_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const repoRoot = ".."

func loadYAMLDocuments(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, path))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	documents := make([]map[string]any, 0)
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var document map[string]any
		if err := decoder.Decode(&document); err != nil {
			if err.Error() == "EOF" {
				break
			}
			t.Fatalf("decode %s: %v", path, err)
		}
		documents = append(documents, document)
	}
	return documents
}

func TestComposeStackStructure(t *testing.T) {
	documents := loadYAMLDocuments(t, "deploy/compose/docker-compose.yaml")
	stack := documents[0]
	services, ok := stack["services"].(map[string]any)
	if !ok {
		t.Fatal("compose file has no services")
	}
	expected := []string{"mysql", "qdrant", "temporal", "temporal-ui", "migrate", "api", "worker", "web"}
	for _, name := range expected {
		if _, ok := services[name]; !ok {
			t.Fatalf("compose service %s missing", name)
		}
	}
	if _, ok := services["redis"]; ok {
		t.Fatal("redis deployed but the codebase has no redis consumer (must not fake capabilities)")
	}
	for _, name := range []string{"mysql", "api", "web"} {
		service := services[name].(map[string]any)
		if _, ok := service["healthcheck"]; !ok {
			t.Fatalf("service %s has no healthcheck", name)
		}
	}
	volumes, ok := stack["volumes"].(map[string]any)
	if !ok {
		t.Fatal("compose file declares no volumes")
	}
	for _, name := range []string{"mysql-data", "qdrant-data"} {
		if _, ok := volumes[name]; !ok {
			t.Fatalf("persistent volume %s missing", name)
		}
	}
	mysql := services["mysql"].(map[string]any)
	if _, ok := mysql["ports"]; ok {
		t.Fatal("mysql must not publish host ports (internal network only)")
	}
}

func TestK8sManifestsStructure(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(repoRoot, "deploy/k8s/*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatal("no k8s manifests found")
	}
	all := make([]map[string]any, 0)
	for _, file := range files {
		all = append(all, loadYAMLDocuments(t, filepath.Join("deploy/k8s", filepath.Base(file)))...)
	}
	kinds := make(map[string]int)
	for _, document := range all {
		if kind, ok := document["kind"].(string); ok {
			kinds[kind]++
		}
	}
	for _, kind := range []string{"Namespace", "Secret", "StatefulSet", "Deployment", "Service", "Job", "HorizontalPodAutoscaler", "NetworkPolicy", "ConfigMap"} {
		if kinds[kind] == 0 {
			t.Fatalf("k8s manifest kind %s missing", kind)
		}
	}
	deployments := 0
	for _, document := range all {
		if document["kind"] != "Deployment" {
			continue
		}
		deployments++
		spec := document["spec"].(map[string]any)
		template := spec["template"].(map[string]any)
		podSpec := template["spec"].(map[string]any)
		if nonRoot, ok := podSpec["securityContext"].(map[string]any); !ok || nonRoot["runAsNonRoot"] == nil {
			// runAsNonRoot 必须显式声明：受官方镜像限制的服务可以声明 false，但不得缺席。
			t.Fatalf("deployment %v must declare securityContext.runAsNonRoot", spec["selector"])
		}
		containers := podSpec["containers"].([]any)
		for _, rawContainer := range containers {
			container := rawContainer.(map[string]any)
			if container["resources"] == nil {
				t.Fatalf("container %v has no resources (requests/limits required)", container["name"])
			}
			if _, ok := container["readinessProbe"]; !ok {
				t.Fatalf("container %v has no readinessProbe", container["name"])
			}
		}
	}
	if deployments < 4 {
		t.Fatalf("expected at least 4 deployments, got %d", deployments)
	}
}

func TestSecretExampleContainsNoRealCredentials(t *testing.T) {
	documents := loadYAMLDocuments(t, "deploy/k8s/secret.example.yaml")
	secret := documents[0]
	data := secret["stringData"].(map[string]any)
	if len(data) == 0 {
		t.Fatal("secret example has no data")
	}
	for key, value := range data {
		text, ok := value.(string)
		if !ok || text == "" {
			t.Fatalf("secret key %s is empty", key)
		}
	}
	if dsn, _ := data["MYSQL_DSN"].(string); !strings.Contains(dsn, "CHANGE-ME") {
		t.Fatal("secret example MYSQL_DSN must use a CHANGE-ME placeholder")
	}
}
