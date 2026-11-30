//go:build e2e

package e2e

// Logs e reinício de serviços (agentport svc) de ponta a ponta:
//
//   - pelo caminho do painel: a API do Companion roda `agentport svc` no
//     container sshd pelo ControlMaster do fixture (o ssh do PATH é um shim
//     com o config isolado), com o binário atual e com um binário anterior ao
//     svc, que o painel tem de reportar como "outdated";
//   - o follow pela sessão SSH real: fechar o ssh encerra o comando de log no
//     servidor (o stdin do svc chega ao fim);
//   - um container real: `agentport svc` no host contra um container
//     agentport-e2e-svc-* publicado pelo Docker, com logs e restart (e a recusa
//     quando o id não é o dono da porta).
//
// Só toca recursos agentport-e2e* criados aqui.

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rafaelb13/agentport/internal/companion"
	"github.com/rafaelb13/agentport/internal/svc"
)

// installServer copia um agentport para o container do fixture.
func installServer(t *testing.T, f *fixture, binary string) {
	t.Helper()
	if out, err := exec.Command("docker", "cp", binary, f.name+":/usr/local/bin/agentport").CombinedOutput(); err != nil {
		t.Fatalf("docker cp: %v\n%s", err, out)
	}
	if out, err := exec.Command("docker", "exec", f.name, "chmod", "755", "/usr/local/bin/agentport").CombinedOutput(); err != nil {
		t.Fatalf("chmod: %v\n%s", err, out)
	}
}

// sshShim põe no PATH um `ssh` que usa o config isolado do fixture, para o
// Companion rodar o ssh de verdade sem tocar em ~/.ssh.
func sshShim(t *testing.T, f *fixture) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nexec " + f.sshPath + " -F " + f.sshConfig + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// svcIntroducedCommit é o commit que introduziu `agentport svc`. A base do
// "servidor antigo" é o pai dele, fixo de propósito: usar merge-base com main
// deixaria de ser antigo assim que a feature do svc entrasse na main.
const svcIntroducedCommit = "c3d2b81"

// oldServerBinary compila o agentport a partir do commit anterior a `svc`,
// para testar o caso de um servidor sem o comando.
func oldServerBinary(t *testing.T) string {
	t.Helper()
	base, err := exec.Command("git", "-C", filepath.Join("..", ".."), "rev-parse", "--verify", svcIntroducedCommit+"^").Output()
	if err != nil {
		t.Skipf("sem o commit %s^ para compilar um agentport antigo: %v", svcIntroducedCommit, err)
	}
	src := t.TempDir()
	archive := exec.Command("sh", "-c", "git -C ../.. archive "+strings.TrimSpace(string(base))+" | tar -x -C "+src)
	if out, err := archive.CombinedOutput(); err != nil {
		t.Fatalf("git archive: %v\n%s", err, out)
	}
	out := filepath.Join(t.TempDir(), "agentport-old")
	build := exec.Command("go", "build", "-o", out, "./cmd/agentport")
	build.Dir = src
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+goarch(), "CGO_ENABLED=0")
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build (antigo): %v\n%s", err, b)
	}
	return out
}

func goarch() string {
	out, err := exec.Command("go", "env", "GOARCH").Output()
	if err != nil {
		return "amd64"
	}
	return strings.TrimSpace(string(out))
}

func panelGet(t *testing.T, control *companion.ControlServer, path string) svc.Result {
	t.Helper()
	response, err := http.Get("http://" + control.State.Address + "/view/" + control.State.ViewToken + "/api/service" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var result svc.Result
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return result
}

func TestServiceLogsThroughTheCompanionOverSSH(t *testing.T) {
	f := fixtureFor(t)
	current := filepath.Join(t.TempDir(), "agentport-linux")
	buildBinary(t, current, "linux", goarch())
	installServer(t, f, current)
	sshShim(t, f)

	control, err := companion.StartControlWith(companion.ControlOptions{
		Profile: "e2esvc",
		Status:  func() any { return map[string]any{} },
		Stop:    func() {},
		Service: func() (*companion.ServiceRemote, error) {
			return &companion.ServiceRemote{Destination: hostAlias, ControlPath: f.ctl}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()

	resolved := panelGet(t, control, "/target?port=3000")
	if !resolved.OK || resolved.Target == nil || resolved.Target.Kind != svc.KindProcess || resolved.Target.PID == 0 || resolved.Target.Process != "python3" {
		t.Fatalf("resolve :3000 = %+v (target %+v)", resolved, resolved.Target)
	}
	t.Logf("resolve :3000 → %+v", *resolved.Target)

	plain := panelGet(t, control, "/logs?port=3000&tail=50")
	if plain.OK || plain.Reason != svc.ReasonPlainProcess {
		t.Errorf("logs :3000 = %+v", plain)
	}
	hidden := panelGet(t, control, "/logs?port=5432")
	if hidden.OK || hidden.Reason != svc.ReasonUnknownOwner {
		t.Errorf("logs :5432 (outro usuário) = %+v", hidden)
	}
	free := panelGet(t, control, "/logs?port=4999")
	if free.OK || free.Reason != svc.ReasonNotListening {
		t.Errorf("logs :4999 = %+v", free)
	}
	changed := panelGet(t, control, "/logs?port=3000&pid="+strconv.Itoa(resolved.Target.PID+1))
	if changed.OK || changed.Reason != svc.ReasonOwnerChanged {
		t.Errorf("logs :3000 com outro pid = %+v", changed)
	}

	// Um agentport anterior ao svc: o painel diz para atualizar.
	installServer(t, f, oldServerBinary(t))
	defer installServer(t, f, current)
	outdated := panelGet(t, control, "/logs?port=3000")
	if outdated.OK || outdated.Reason != companion.ReasonOutdated {
		t.Errorf("servidor antigo = %+v", outdated)
	}
	t.Logf("servidor antigo → %s: %s", outdated.Reason, outdated.Message)
}

// O follow pela sessão SSH real: o docker deste container é um substituto que
// imprime uma linha a cada 100 ms para `docker logs --follow`. Matar o ssh (o
// que o Companion faz quando o painel fecha) tem de encerrá-lo no servidor.
func TestFollowEndsOnTheServerWhenTheSSHSessionCloses(t *testing.T) {
	f := fixtureFor(t)
	current := filepath.Join(t.TempDir(), "agentport-linux")
	buildBinary(t, current, "linux", goarch())
	installServer(t, f, current)
	shim := "#!/bin/sh\n# agentport-e2e: stand-in for docker logs --follow\ni=0\nwhile :; do echo \"2026-11-30T12:00:00.${i}Z line $i\"; i=$((i+1)); sleep 0.1; done\n"
	write := exec.Command("docker", "exec", "-i", f.name, "sh", "-c", "cat > /usr/local/bin/docker && chmod 755 /usr/local/bin/docker")
	write.Stdin = strings.NewReader(shim)
	if out, err := write.CombinedOutput(); err != nil {
		t.Fatalf("instalar o docker substituto: %v\n%s", err, out)
	}
	defer exec.Command("docker", "exec", f.name, "rm", "-f", "/usr/local/bin/docker").Run()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, f.sshPath, "-F", f.sshConfig, "-T", "-S", f.ctl, "-o", "ControlMaster=no", hostAlias,
		`sh -lc 'PATH="$HOME/.local/bin:$PATH" exec agentport svc logs --container 4f2a9c1e7b3d --follow'`)
	stdin, _ := cmd.StdinPipe() // fica aberto, como no Companion
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(stdout)
	for i := 0; i < 5; i++ {
		line, err := reader.ReadString('\n')
		if err != nil || !strings.Contains(line, "line ") {
			t.Fatalf("linha %d: %q %v", i, line, err)
		}
	}
	// A imagem não tem ps: as linhas de comando vêm de /proc.
	const processes = `for f in /proc/[0-9]*/cmdline; do tr '\0' ' ' < "$f" 2>/dev/null; echo; done`
	running := func() bool {
		out, _ := exec.Command("docker", "exec", f.name, "sh", "-c", processes+" | grep -c '[/]usr/local/bin/docker'").Output()
		n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
		return n > 0
	}
	if !running() {
		t.Fatal("o comando de log não aparece no servidor durante o follow")
	}
	// O painel fechou: o Companion mata o ssh.
	cancel()
	_ = cmd.Wait()
	deadline := time.Now().Add(10 * time.Second)
	for running() {
		if time.Now().After(deadline) {
			out, _ := exec.Command("docker", "exec", f.name, "sh", "-c", processes).Output()
			t.Fatalf("o comando de log continua no servidor depois do fim da sessão:\n%s", out)
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Log("o docker logs --follow (substituto) terminou no servidor junto com a sessão SSH")
}

// Um container real do Docker deste host: agentport svc resolve, logs e
// restart pela porta publicada, e a recusa quando o id não é o do dono.
func TestServiceLogsAndRestartOfARealContainer(t *testing.T) {
	f := fixtureFor(t) // a imagem do fixture tem python3 e o serve.py
	bin := filepath.Join(t.TempDir(), "agentport")
	buildBinary(t, bin, "", "")
	name := "agentport-e2e-svc-" + f.id
	if out, err := run("docker", "run", "-d", "--name", name, "-p", "127.0.0.1::8080", "--entrypoint", "python3", f.image,
		"-u", "/opt/e2e/serve.py", "0.0.0.0", "8080", "svc-8080"); err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	defer run("docker", "rm", "-f", name)
	// A porta do host é efêmera: um restart pode trocá-la, então ela é lida de novo.
	publishedPort := func() int {
		published, err := run("docker", "port", name, "8080/tcp")
		if err != nil {
			t.Fatalf("docker port: %v", err)
		}
		address := strings.TrimSpace(strings.Split(string(published), "\n")[0])
		port, err := strconv.Atoi(address[strings.LastIndex(address, ":")+1:])
		if err != nil {
			t.Fatalf("porta publicada %q", address)
		}
		return port
	}
	port := publishedPort()
	waitBody := func(port int) {
		deadline := time.Now().Add(20 * time.Second)
		for {
			if body, err := httpGet(port); err == nil && strings.Contains(body, "svc-8080") {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("o container não respondeu em 127.0.0.1:%d", port)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	waitBody(port)

	agentport := func(args ...string) (svc.Result, int) {
		cmd := exec.Command(bin, append([]string{"svc"}, args...)...)
		out, err := cmd.Output()
		code := 0
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		}
		var result svc.Result
		if jsonErr := json.Unmarshal(out, &result); jsonErr != nil {
			t.Fatalf("agentport svc %v: %v (saída %q)", args, jsonErr, out)
		}
		return result, code
	}
	p := strconv.Itoa(port)
	resolved, _ := agentport("resolve", "--port", p, "--json")
	if !resolved.OK || resolved.Target == nil || resolved.Target.Kind != svc.KindContainer || resolved.Target.Container != name || !svc.ValidContainerID(resolved.Target.ContainerID) {
		t.Fatalf("resolve :%d = %+v (target %+v)", port, resolved, resolved.Target)
	}
	id := resolved.Target.ContainerID
	t.Logf("resolve :%d → %+v", port, *resolved.Target)

	logs, _ := agentport("logs", "--port", p, "--container", id, "--tail", "20", "--json")
	if !logs.OK || len(logs.Lines) == 0 || !strings.Contains(strings.Join(logs.Lines, "\n"), "pronto") {
		t.Fatalf("logs = %+v", logs)
	}
	t.Logf("logs: %q (cursor %d, boundary %d)", logs.Lines, logs.Cursor, logs.Boundary)

	started := func() string {
		out, err := run("docker", "inspect", "-f", "{{.State.StartedAt}}", name)
		if err != nil {
			t.Fatalf("docker inspect: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	before := started()
	refused, code := agentport("restart", "--port", p, "--container", "0123456789ab", "--json")
	if refused.OK || refused.Reason != svc.ReasonOwnerChanged || code != 3 {
		t.Fatalf("restart com outro id = %+v (status %d)", refused, code)
	}
	if after := started(); after != before {
		t.Fatalf("o container reiniciou apesar da recusa (%s → %s)", before, after)
	}
	restarted, code := agentport("restart", "--port", p, "--container", id, "--json")
	if !restarted.OK || code != 0 {
		t.Fatalf("restart = %+v (status %d)", restarted, code)
	}
	if after := started(); after == before {
		t.Fatalf("StartedAt não mudou depois do restart (%s)", after)
	}
	port = publishedPort()
	waitBody(port)
	again, _ := agentport("logs", "--port", strconv.Itoa(port), "--container", id, "--tail", "20", "--json")
	if !again.OK || strings.Count(strings.Join(again.Lines, "\n"), "pronto") < 2 {
		t.Fatalf("logs depois do restart = %+v", again)
	}
	t.Logf("logs depois do restart: %q", again.Lines)

	// Follow com o docker logs real: as linhas desde o cursor chegam, e o fim do
	// stdin (o fim da sessão SSH, no servidor) encerra o comando.
	follow := exec.Command(bin, "svc", "logs", "--port", strconv.Itoa(port), "--container", id, "--follow", "--since", strconv.FormatInt(logs.Cursor, 10))
	stdin, _ := follow.StdinPipe()
	stdout, err := follow.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := follow.Start(); err != nil {
		t.Fatal(err)
	}
	first, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.Contains(first, "pronto") {
		t.Fatalf("follow: %q %v", first, err)
	}
	_ = stdin.Close()
	done := make(chan error, 1)
	go func() { done <- follow.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("follow terminou com erro: %v", err)
		}
	case <-time.After(10 * time.Second):
		_ = follow.Process.Kill()
		t.Fatal("o follow não terminou com o fim do stdin")
	}
	t.Logf("follow: %q, encerrado pelo fim do stdin", strings.TrimSpace(first))
}
