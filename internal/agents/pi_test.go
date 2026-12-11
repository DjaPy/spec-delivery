package agents

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"text/template"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/execgroup"
)

func TestPiLaunch(t *testing.T) {
	testPrintLaunch(t, Pi, "0.84.2", func(sdd string) Executor { return PiExecutor{SDD: sdd} },
		"\n--model\nявная модель\n")
}

func testPrintLaunch(t *testing.T, id ID, version string, executor func(string) Executor, modelArg string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, string(id))
	// Подмена программы проверяет границы передачи аргументов и задания без модели.
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = --version ]; then printf '%s\\n' '" + version + "'; exit; fi\n" +
		"/bin/pwd -P\nprintf '%s\\n' \"$@\"\n/bin/cat\n"
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	p := executor(filepath.Join(dir, "sdd"))
	require.NoError(t, p.Preflight(t.Context()))
	wd := t.TempDir()
	req := Request{
		Dir: wd, Prompt: "Сохранить `кавычки` и $(не выполнять)", Model: "явная модель",
		ContextFile: filepath.Join(dir, "описание задания.json"), RuntimeDir: dir, Timeout: time.Second * 10,
	}
	got, err := p.Launch(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, execgroup.Passed, got.State)
	assert.Contains(t, got.Tail, "\n-e\n")
	assert.Contains(t, got.Tail, "\n--no-extensions\n")
	assert.Contains(t, got.Tail, modelArg+req.Prompt)
	resolved, err := filepath.EvalSymlinks(wd)
	require.NoError(t, err)
	assert.Contains(t, got.Tail, resolved+"\n")
	extensions, err := filepath.Glob(filepath.Join(dir, "sdd-"+string(id)+"-*.ts"))
	require.NoError(t, err)
	require.Len(t, extensions, 1)
}

func TestPiExtension(t *testing.T) {
	const check = `const ctx = { cwd: process.cwd() };
if (call({toolName:"read",input:{path:"docs.md"}}, ctx) !== undefined) process.exit(1);
if (call({toolName:"read",input:{path:"git.repo"}}, ctx)?.reason !== "запрещено") process.exit(5);
if (call({toolName:"edit",input:{path:"git.repo",edits:[{oldText:"a",newText:"b"}]}}, ctx)?.reason !== "запрещено") process.exit(2);
if (!call({toolName:"bash",input:{command:"uncertain"}}, ctx)?.reason.startsWith("Требуется решение человека")) process.exit(3);
if (!call({toolName:"missing",input:{}}, ctx)?.block) process.exit(4);`
	testExtension(t, Pi, piExtension, check)
}

func testExtension(t *testing.T, id ID, source *template.Template, check string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("для проверки расширения нужен Node.js")
	}
	dir := t.TempDir()
	tool := filepath.Join(dir, "sdd fake")
	const guard = "#!/bin/sh\nread_request=$(/bin/cat)\n" +
		"case \"$read_request\" in\n" +
		"  *git.repo*) printf '{\"schema\":1,\"decision\":\"deny\",\"message\":\"запрещено\"}';;\n" +
		"  *operation*read*path*docs.md*|*operation*read*path*\\\".\\\"*) printf '{\"schema\":1,\"decision\":\"allow\",\"message\":\"чтение\"}';;\n" +
		"  *uncertain*) printf '{\"schema\":1,\"decision\":\"ask\",\"message\":\"неопределённость\"}';;\n" +
		"  *) exit 1;;\nesac\n"
	require.NoError(t, os.WriteFile(tool, []byte(guard), 0o700))
	req := Request{RuntimeDir: dir, ContextFile: filepath.Join(dir, "context.json")}
	extension, err := writeExtension(id, tool, req, source)
	require.NoError(t, err)
	// Содержимое расширения использует только синтаксис JavaScript.
	module := extension + ".mjs"
	require.NoError(t, os.Rename(extension, module))
	const setup = `let call;
const { default: register } = await import(process.argv[1]);
register({ on(name, handler) {
  if (name !== "tool_call") throw Error(name);
  call = handler;
}});
`
	result, err := execgroup.Execute(t.Context(), execgroup.Request{
		Path: node, Args: []string{"--input-type=module", "-e", setup + check, module}, Dir: dir,
		Timeout: 10 * time.Second,
	})
	require.NoError(t, err)
	assert.Equal(t, execgroup.Passed, result.State, "%+v", result)
}
