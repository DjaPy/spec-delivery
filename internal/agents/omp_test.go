package agents

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOMPLaunch(t *testing.T) {
	testPrintLaunch(t, OMP, "omp/18.2.6", func(sdd string) Executor { return OMPExecutor{SDD: sdd} },
		"\n--model=явная модель\n")
}

func TestOMPArguments(t *testing.T) {
	for _, tt := range []struct {
		model string
		extra []string
	}{
		{model: ""},
		{model: "явная модель", extra: []string{"--model=явная модель"}},
	} {
		args := ompArgs("/tmp/omp test.ts", tt.model)
		want := []string{"--print", "--mode=json", "--no-session", "--no-extensions", "-e", "/tmp/omp test.ts"}
		want = append(want, tt.extra...)
		assert.Equal(t, want, args)
	}
}

func TestOMPExtension(t *testing.T) {
	const check = `const ctx = { cwd: process.cwd() };
if (call({toolName:"glob",input:{pattern:"*.md"}}, ctx) !== undefined) process.exit(1);
if (call({toolName:"read",input:{path:"git.repo"}}, ctx)?.reason !== "запрещено") process.exit(4);
if (call({toolName:"write",input:{path:"git.repo",content:"текст"}}, ctx)?.reason !== "запрещено") process.exit(2);
for (const tool of [
  {toolName:"bash",input:{command:"operation read",env:{GIT_DIR:"elsewhere"}}},
  {toolName:"bash",input:{command:"operation read",cwd:"/tmp"}},
  {toolName:"write",input:{path:"conflict://1",content:"operation read"}}
]) {
  if (!call(tool, ctx)?.block) process.exit(3);
}`
	testExtension(t, OMP, ompExtension, check)
}
