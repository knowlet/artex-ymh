package server

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func deploymentFixture(t *testing.T, script string, commands ...string) (string, string, string) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join("..", script))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, script), raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range commands {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s unavailable", name)
		}
		if err := os.Symlink(path, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir, bin, bash
}

func deploymentRun(t *testing.T, dir, bin, bash, script, input string, args ...string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash, append([]string{filepath.Join(dir, script)}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+bin, "HOME="+dir, "ARTEX_PG_DSN=", "PGPASSWORD=", "ARTEX_TEST_SQL_CAPTURE="+filepath.Join(dir, "sql"), "ARTEX_TEST_PASSWORD_CAPTURE="+filepath.Join(dir, "password"))
	cmd.Stdin = strings.NewReader(input)
	return cmd.CombinedOutput()
}

func TestInstallerMissingDockerDoesNotFetchOrExecute(t *testing.T) {
	dir, bin, bash := deploymentFixture(t, "install.sh", "dirname")
	marker := filepath.Join(dir, "remote-code-ran")
	if err := os.WriteFile(filepath.Join(bin, "curl"), []byte("#!/bin/sh\n: > '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	out, err := deploymentRun(t, dir, bin, bash, "install.sh", "1\n")
	if err == nil || !strings.Contains(string(out), "https://docs.docker.com/engine/install/") {
		t.Fatalf("missing Docker did not fail with manual installation instructions: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("installer fetched remote code")
	}
}

func installerPythonStub(t *testing.T, bin string) {
	t.Helper()
	body := "#!/bin/sh\n# Deployment test stub for install.sh config JSON generation.\ncat <<JSON\n{\n  \"database\": {\n    \"host\": \"$DB_HOST\",\n    \"port\": $DB_PORT,\n    \"user\": \"$DB_USER\",\n    \"password\": \"$DB_PASS\",\n    \"dbname\": \"$DB_NAME\",\n    \"sslmode\": \"$DB_SSL\"\n  }\n}\nJSON\n"
	if err := os.WriteFile(filepath.Join(bin, "python3"), []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
}

func installerDockerStub(t *testing.T, dir, bin string) {
	t.Helper()
	body := "#!/bin/sh\nif [ \"$1\" = info ]; then\n  printf '%s\\n' testdaemon\n  exit 0\nfi\nif [ \"$1\" = image ]; then\n  printf '%s\\n' 'sha256:fixturepostgres'\n  exit 0\nfi\nif [ \"$1\" = create ]; then\n  printf '%s\\n' testlockid\n  exit 0\nfi\nif [ \"$1\" = start ]; then\n  exit 0\nfi\nif [ \"$1\" = run ]; then\n  printf '%s\\n' testlockid\n  exit 0\nfi\nif [ \"$1\" = container ] || [ \"$1\" = inspect ]; then\n  printf '%s\\n' true\n  exit 0\nfi\nif [ \"$1\" = rm ]; then\n  exit 0\nfi\nif [ \"$1\" = compose ] && [ \"$2\" = config ]; then\n  prev=\n  for arg in \"$@\"; do\n    if [ \"$prev\" = -o ]; then\n      printf '%s\\n' 'services:' '  postgres:' '    image: postgres:16-alpine' > \"$arg\"\n      exit 0\n    fi\n    prev=$arg\n  done\n  printf '%s\\n' '{\"services\":{\"postgres\":{\"image\":\"postgres:16-alpine\",\"volumes\":[{\"type\":\"volume\",\"source\":\"pgdata\",\"target\":\"/var/lib/postgresql/data\"}]}},\"volumes\":{\"pgdata\":{\"name\":\"fixture_pgdata\"}}}'\n  exit 0\nfi\nif [ \"$1\" = compose ] && [ \"$2\" = run ]; then\n  : > postgres-preflight-ran\nfi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "scripts"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"check_postgres_version.sh", "docker_update_lock.sh"} {
		raw, err := os.ReadFile(filepath.Join("..", "scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "scripts", name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInstallerCreatesPrivateConfigOverExistingPublicFile(t *testing.T) {
	dir, bin, bash := deploymentFixture(t, "install.sh", "dirname", "mktemp", "cat", "chmod", "mv")
	installerPythonStub(t, bin)
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := deploymentRun(t, dir, bin, bash, "install.sh", "2\n1\ndb\n5432\nfixture\nsynthetic-db-password\nfixture\ndisable\n")
	if err == nil {
		t.Fatal("fixture deliberately has no Go compiler")
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("config permissions: %v %v", st, err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "synthetic-db-password") {
		t.Fatal("installer did not write fixture config")
	}
}

func TestInstallerCreatesPrivateDotEnv(t *testing.T) {
	dir, bin, bash := deploymentFixture(t, "install.sh", "bash", "dirname", "cp", "chmod", "head", "base64", "tr", "sed", "rm", "mkdir", "find", "id", "cksum", "awk", "cat", "date", "readlink", "python3", "mktemp")
	installerDockerStub(t, dir, bin)
	if err := os.WriteFile(filepath.Join(dir, ".env.example"), []byte("POSTGRES_PASSWORD=\nANTHROPIC_API_KEY=\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := deploymentRun(t, dir, bin, bash, "install.sh", "1\nsynthetic-db-password\nsynthetic-api-key\n"); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, ".env"))
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("env permissions: %v %v", st, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "postgres-preflight-ran")); err != nil {
		t.Fatalf("installer did not run PostgreSQL preflight: %v", err)
	}
}

func TestInstallerTightensExistingDotEnv(t *testing.T) {
	dir, bin, bash := deploymentFixture(t, "install.sh", "bash", "dirname", "chmod", "mkdir", "find", "id", "cksum", "awk", "cat", "rm", "tr", "date", "readlink", "python3", "mktemp")
	installerDockerStub(t, dir, bin)
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("POSTGRES_PASSWORD=synthetic-secret\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := deploymentRun(t, dir, bin, bash, "install.sh", "1\n"); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("existing env permissions: %v %v", st, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "postgres-preflight-ran")); err != nil {
		t.Fatalf("installer did not run PostgreSQL preflight: %v", err)
	}
}

func TestResetReadsDotEnvAsLiteralAllowlistedData(t *testing.T) {
	dir, bin, bash := deploymentFixture(t, "reset-password.sh", "cat", "wc")
	docker := "#!/bin/sh\nprintf '%s' \"$PGPASSWORD\" > \"$ARTEX_TEST_PASSWORD_CAPTURE\"\ncat > \"$ARTEX_TEST_SQL_CAPTURE\"\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(docker), 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "evaluated")
	password := "literal $(touch " + marker + ") # not code"
	env := "POSTGRES_USER='fixture user'\nPOSTGRES_DB=fixture\nPOSTGRES_PASSWORD='" + password + "'\nSQL=attacker-replacement\nPATH=/missing\ntouch " + marker + "\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := deploymentRun(t, dir, bin, bash, "reset-password.sh", "", "-m", "docker", "--exec", "docker", "-p", "synthetic-new-password", "-y"); err != nil {
		t.Fatalf("reset: %v: %s", err, out)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("dotenv content executed as shell")
	}
	got, _ := os.ReadFile(filepath.Join(dir, "password"))
	if string(got) != password {
		t.Fatal("literal quoted password changed")
	}
	sql, _ := os.ReadFile(filepath.Join(dir, "sql"))
	if strings.Contains(string(sql), "attacker-replacement") || !strings.Contains(string(sql), "BEGIN;") || !strings.Contains(string(sql), "auth.key_version") {
		t.Fatal("dotenv overrode reset SQL")
	}
}

func TestResetRejectsDotEnvExpansionWithoutExecutingIt(t *testing.T) {
	dir, bin, bash := deploymentFixture(t, "reset-password.sh", "cat", "wc")
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 99\n"), 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "evaluated")
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("POSTGRES_PASSWORD=$(touch "+marker+")\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := deploymentRun(t, dir, bin, bash, "reset-password.sh", "", "-m", "docker", "--exec", "docker", "-p", "synthetic-new-password", "-y")
	if err == nil {
		t.Fatal("unsupported dotenv expansion accepted")
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() == 99 {
		t.Fatalf("dotenv parser did not reject before docker: %v: %s", err, out)
	}
	if !strings.Contains(string(out), "格式不受支持") && !strings.Contains(string(out), "需要字面单引号值") {
		t.Fatalf("unexpected dotenv rejection: %s", out)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("dotenv expansion executed")
	}
}

func TestResetDoesNotLogDSNPassword(t *testing.T) {
	dir, bin, bash := deploymentFixture(t, "reset-password.sh", "cat")
	if err := os.WriteFile(filepath.Join(bin, "psql"), []byte("#!/bin/sh\ncat >/dev/null\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, dsn := range []string{"postgres://fixture:synthetic-secret@localhost/fixture", "host=localhost password='synthetic-secret' dbname=fixture", "postgres://u:synthetic-secret%zz@localhost/fixture"} {
		out, err := deploymentRun(t, dir, bin, bash, "reset-password.sh", "", "-m", "local", "--dsn", dsn, "-p", "synthetic-new-password", "-y")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out), "synthetic-secret") {
			t.Fatal("reset script logged DSN credential")
		}
	}
}
