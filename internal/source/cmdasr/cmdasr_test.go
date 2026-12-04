package cmdasr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/cxyfer/notesteme/internal/config"
	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/toolexec"
)

type stubRunner struct {
	fn   func(ctx context.Context, c toolexec.Cmd) (toolexec.Result, error)
	cmds []toolexec.Cmd
}

func (s *stubRunner) Run(ctx context.Context, c toolexec.Cmd) (toolexec.Result, error) {
	s.cmds = append(s.cmds, c)
	if s.fn != nil {
		return s.fn(ctx, c)
	}
	return toolexec.Result{}, nil
}

func TestTranscribeTemplateExpansionAndFormats(t *testing.T) {
	ctx := context.Background()

	t.Run("whisperx-json with words and hallucination filter", func(t *testing.T) {
		dir := t.TempDir()
		audio := filepath.Join(dir, "my; $(talk).m4a")
		if err := os.WriteFile(audio, []byte("A"), 0o600); err != nil {
			t.Fatal(err)
		}
		var outDirSeen string
		runner := &stubRunner{fn: func(_ context.Context, c toolexec.Cmd) (toolexec.Result, error) {
			outDirSeen = c.Dir
			outFile := filepath.Join(c.Dir, "my; $(talk).json")
			payload := `{
				"language": "chinese",
				"duration": 15.5,
				"segments": [
					{
						"start": 0.5, "end": 2.5, "text": " 你好世界 ",
						"no_speech_prob": 0.6, "compression_ratio": 2.4,
						"words": [
							{"word": "你好", "start": 0.5, "end": 1.4},
							{"word": "42"},
							{"word": "世界", "start": 1.5, "end": 2.5}
						]
					},
					{
						"start": 3.0, "end": 5.0, "text": "謝謝觀看",
						"no_speech_prob": 0.61, "compression_ratio": 2.41
					}
				]
			}`
			if err := os.WriteFile(outFile, []byte(payload), 0o600); err != nil {
				t.Fatal(err)
			}
			return toolexec.Result{}, nil
		}}

		c := &Client{
			Provider: config.ASRProvider{
				ID:   "whisperx",
				Type: config.ASRTypeCommand,
				Command: []string{
					"whisperx", "{audio}", "--output_dir", "{out}", "--stem", "{stem}", "--lang", "{lang}",
				},
				Output: config.ASROutput{Format: "whisperx-json", Path: "{out}/{stem}.json"},
			},
			Runner:   runner,
			LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		}

		res, err := c.Transcribe(ctx, audio, dir, "zh-TW")
		if err != nil {
			t.Fatal(err)
		}
		if len(runner.cmds) != 1 {
			t.Fatalf("cmds = %d", len(runner.cmds))
		}
		cmd := runner.cmds[0]
		if cmd.Path != "/usr/bin/whisperx" {
			t.Errorf("Path = %q", cmd.Path)
		}
		wantArgs := []string{audio, "--output_dir", outDirSeen, "--stem", "my; $(talk)", "--lang", "zh"}
		if !slices.Equal(cmd.Args, wantArgs) {
			t.Errorf("Args = %#v, want %#v", cmd.Args, wantArgs)
		}
		fi, err := os.Stat(outDirSeen)
		if err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("outDir mode = %v, err = %v", fi, err)
		}
		if res.Lang != "zh" || res.Timing != "word" || res.DurationS != 15.5 {
			t.Errorf("res = %+v", res)
		}
		if len(res.Cues) != 1 || res.Cues[0].Text != "你好世界" || len(res.Cues[0].Words) != 2 {
			t.Errorf("cues = %+v", res.Cues)
		}
	})

	t.Run("whisperx-json without words uses segment or override timing", func(t *testing.T) {
		data := []byte(`{"language":"en","segments":[{"start":0,"end":1,"text":"hi"}]}`)
		res, err := ParseOutput("whisperx-json", "", data)
		if err != nil || res.Timing != "segment" {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
		res2, err := ParseOutput("whisperx-json", "cue", data)
		if err != nil || res2.Timing != "cue" {
			t.Fatalf("res2 = %+v, err = %v", res2, err)
		}
	})

	t.Run("srt", func(t *testing.T) {
		data := []byte("1\n00:00:01,000 --> 00:00:03,000\nHello\n\n2\n00:00:04,000 --> 00:00:05,000\n   \n")
		res, err := ParseOutput("srt", "", data)
		if err != nil {
			t.Fatal(err)
		}
		if res.Timing != "cue" || len(res.Cues) != 1 || res.Cues[0].Text != "Hello" {
			t.Errorf("res = %+v", res)
		}
	})

	t.Run("vtt with word tags", func(t *testing.T) {
		data := []byte("WEBVTT\n\n00:00:00.000 --> 00:00:02.000\n<00:00:00.000><c>Hello</c><00:00:01.000><c> world</c>\n")
		res, err := ParseOutput("vtt", "", data)
		if err != nil {
			t.Fatal(err)
		}
		if res.Timing != "word" || len(res.Cues) != 1 || len(res.Cues[0].Words) != 2 {
			t.Errorf("res = %+v", res)
		}
	})

	t.Run("notesteme-cues+json", func(t *testing.T) {
		good := []byte(`{
			"lang":"en","variant":"source",
			"cues":[
				{"index":1,"start_ms":0,"end_ms":1000,"text":"First","timing":"source","words":[{"text":"First","start_ms":0,"end_ms":1000}]},
				{"index":2,"start_ms":1000,"end_ms":2000,"text":"Second"}
			]
		}`)
		res, err := ParseOutput("notesteme-cues+json", "", good)
		if err != nil || res.Lang != "en" || res.Timing != "word" || len(res.Cues) != 2 || res.Cues[1].Timing != subtitle.TimingSource {
			t.Fatalf("res = %+v, err = %v", res, err)
		}

		for name, bad := range map[string]string{
			"negative start":      `{"cues":[{"start_ms":-1,"end_ms":100,"text":"a"}]}`,
			"end before start":    `{"cues":[{"start_ms":200,"end_ms":100,"text":"a"}]}`,
			"non-monotonic cues":  `{"cues":[{"start_ms":500,"end_ms":600,"text":"a"},{"start_ms":400,"end_ms":700,"text":"b"}]}`,
			"negative word":       `{"cues":[{"start_ms":0,"end_ms":500,"text":"a","words":[{"text":"a","start_ms":-1,"end_ms":100}]}]}`,
			"non-monotonic words": `{"cues":[{"start_ms":0,"end_ms":500,"text":"a b","words":[{"text":"a","start_ms":200,"end_ms":300},{"text":"b","start_ms":100,"end_ms":200}]}]}`,
			"unknown variant":     `{"variant":"bogus","cues":[{"start_ms":0,"end_ms":100,"text":"a"}]}`,
			"unknown timing":      `{"cues":[{"start_ms":0,"end_ms":100,"text":"a","timing":"bogus"}]}`,
		} {
			if _, err := ParseOutput("notesteme-cues+json", "", []byte(bad)); err == nil {
				t.Errorf("%s: expected error", name)
			}
		}
	})
}

func TestStrictEnvIsolation(t *testing.T) {
	t.Setenv("NOTESTEME_HOST_SECRET", "do-not-leak")
	t.Setenv("HOME", "/should/not/inherit")

	dir := t.TempDir()
	script := filepath.Join(dir, "envdump.sh")
	// 輸出自身取得的環境變數到 {out}/out.srt（先寫 env 驗證再寫合法 SRT）。
	body := `#!/bin/sh
env > "$1/env.txt"
printf "1\n00:00:00,000 --> 00:00:01,000\nok\n" > "$1/out.srt"
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	audio := filepath.Join(dir, "in.m4a")
	if err := os.WriteFile(audio, []byte("A"), 0o600); err != nil {
		t.Fatal(err)
	}

	runner := toolexec.New(map[string]string{
		"PATH":            os.Getenv("PATH"),
		"HOME":            "/isolated/home",
		"HF_HOME":         "/models/hf",
		"OPENAI_API_KEY":  "sk-secret",
		"NOTESTEME_OTHER": "nope",
	})

	// 1. EnvAllowlist 為空：傳給 Runner 的 Cmd.Env 必須是非 nil 空切片，且執行時不得繼承任何程序或預設環境變數（PATH、HOME、LANG 等）。
	spy := &stubRunner{fn: func(_ context.Context, c toolexec.Cmd) (toolexec.Result, error) {
		if c.Env == nil || len(c.Env) != 0 {
			t.Errorf("空 allowlist 時 Cmd.Env 應為非 nil 空切片，實際 %#v", c.Env)
		}
		_ = os.WriteFile(filepath.Join(c.Dir, "out.srt"), []byte("1\n00:00:00,000 --> 00:00:01,000\nok\n"), 0o600)
		return toolexec.Result{}, nil
	}}
	workSpy := t.TempDir()
	cSpy := &Client{
		Provider: config.ASRProvider{
			ID:      "empty-spy",
			Type:    config.ASRTypeCommand,
			Command: []string{script, "{out}"},
			Output:  config.ASROutput{Format: "srt", Path: "{out}/out.srt"},
		},
		Runner: spy,
		Env:    map[string]string{"PATH": os.Getenv("PATH"), "HOME": "/isolated/home"},
	}
	if _, err := cSpy.Transcribe(context.Background(), audio, workSpy, ""); err != nil {
		t.Fatal(err)
	}

	work1 := t.TempDir()
	c1 := &Client{
		Provider: config.ASRProvider{
			ID:      "empty-env",
			Type:    config.ASRTypeCommand,
			Command: []string{script, "{out}"},
			Output:  config.ASROutput{Format: "srt", Path: "{out}/out.srt"},
		},
		Runner: runner,
		Env:    map[string]string{"PATH": os.Getenv("PATH"), "HOME": "/isolated/home"},
	}
	if _, err := c1.Transcribe(context.Background(), audio, work1, ""); err != nil {
		t.Fatal(err)
	}
	env1, err := os.ReadFile(filepath.Join(work1, "cmd-out", "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// /bin/sh 啟動時會自行設定目前工作目錄的 PWD；除 PWD 外不得出現任何環境變數。
	for _, line := range strings.Split(strings.TrimSpace(string(env1)), "\n") {
		if line != "" && !strings.HasPrefix(line, "PWD=") {
			t.Errorf("空 allowlist 不該出現環境變數 %q", line)
		}
	}

	// 2. EnvAllowlist 只允許 HF_HOME：不得洩漏 PATH、HOME、OPENAI_API_KEY、NOTESTEME_HOST_SECRET。
	work2 := t.TempDir()
	c2 := &Client{
		Provider: config.ASRProvider{
			ID:           "allow-hf",
			Type:         config.ASRTypeCommand,
			Command:      []string{script, "{out}"},
			Output:       config.ASROutput{Format: "srt", Path: "{out}/out.srt"},
			EnvAllowlist: []string{"HF_HOME"},
		},
		Runner: runner,
		Env: map[string]string{
			"PATH":           os.Getenv("PATH"),
			"HF_HOME":        "/models/hf",
			"OPENAI_API_KEY": "sk-secret",
		},
	}
	if _, err := c2.Transcribe(context.Background(), audio, work2, ""); err != nil {
		t.Fatal(err)
	}
	env2, err := os.ReadFile(filepath.Join(work2, "cmd-out", "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var gotVars []string
	for _, line := range strings.Split(strings.TrimSpace(string(env2)), "\n") {
		if line != "" && !strings.HasPrefix(line, "PWD=") {
			gotVars = append(gotVars, line)
		}
	}
	if !slices.Equal(gotVars, []string{"HF_HOME=/models/hf"}) {
		t.Errorf("allowlist 應該只有 HF_HOME，實際：%v", gotVars)
	}
}

func TestBinaryResolutionAndCommand0TemplateForbidden(t *testing.T) {
	dir := t.TempDir()
	audio := filepath.Join(dir, "a.m4a")
	_ = os.WriteFile(audio, []byte("A"), 0o600)

	// Command[0] 含模板變數：permanent 錯誤，不執行。
	runner := &stubRunner{}
	c := &Client{
		Provider: config.ASRProvider{
			ID:      "tpl",
			Type:    config.ASRTypeCommand,
			Command: []string{"{audio}", "--flag"},
			Output:  config.ASROutput{Format: "srt", Path: "{out}/a.srt"},
		},
		Runner: runner,
	}
	_, err := c.Transcribe(context.Background(), audio, dir, "")
	if cls, ok := errclass.ClassOf(err); !ok || cls != errclass.ClassPermanent || len(runner.cmds) != 0 {
		t.Fatalf("expected permanent without running, got %v (cmds=%d)", err, len(runner.cmds))
	}

	// 找不到指令（bare name）：needs_action（修改設定檔），且不包 ErrNotConfigured。
	cMissing := &Client{
		Provider: config.ASRProvider{
			ID:      "missing-bin",
			Type:    config.ASRTypeCommand,
			Command: []string{"no-such-tool", "{audio}"},
			Output:  config.ASROutput{Format: "srt", Path: "{out}/a.srt"},
		},
		Runner:   runner,
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
	}
	_, err = cMissing.Transcribe(context.Background(), audio, dir, "")
	var ce *errclass.Error
	if !errors.As(err, &ce) || ce.Class != errclass.ClassNeedsAction || errors.Is(err, errclass.ErrNotConfigured) {
		t.Fatalf("expected needs_action (without ErrNotConfigured), got %#v", err)
	}
	if !slices.Equal(ce.Actions, []string{ActionEditConfig}) {
		t.Errorf("actions = %v", ce.Actions)
	}

	// 含 `/` 但沒有執行權限：直接檢查並回傳 needs_action。
	nonExec := filepath.Join(dir, "tool")
	_ = os.WriteFile(nonExec, []byte("x"), 0o644)
	cNoExec := &Client{
		Provider: config.ASRProvider{
			ID:      "no-exec",
			Type:    config.ASRTypeCommand,
			Command: []string{nonExec, "{audio}"},
			Output:  config.ASROutput{Format: "srt", Path: "{out}/a.srt"},
		},
		Runner: runner,
	}
	_, err = cNoExec.Transcribe(context.Background(), audio, dir, "")
	if cls, ok := errclass.ClassOf(err); !ok || cls != errclass.ClassNeedsAction {
		t.Fatalf("expected needs_action, got %v", err)
	}
}

func TestSandboxedOutputRejectsEscapesSymlinksSpecialFilesAndOversize(t *testing.T) {
	ctx := context.Background()
	outsideFile := filepath.Join(t.TempDir(), "secret.srt")
	_ = os.WriteFile(outsideFile, []byte("1\n00:00:00,000 --> 00:00:01,000\nsecret\n"), 0o600)

	binDir := t.TempDir()
	bin := filepath.Join(binDir, "ok")
	_ = os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)

	newCmd := func(outPath string, setup func(outDir string)) (*Client, string, string) {
		dir := t.TempDir()
		audio := filepath.Join(dir, "a.m4a")
		_ = os.WriteFile(audio, []byte("A"), 0o600)
		runner := &stubRunner{fn: func(_ context.Context, cmd toolexec.Cmd) (toolexec.Result, error) {
			if setup != nil {
				setup(cmd.Dir)
			}
			return toolexec.Result{}, nil
		}}
		return &Client{
			Provider: config.ASRProvider{
				ID:      "sb",
				Type:    config.ASRTypeCommand,
				Command: []string{bin, "{audio}"},
				Output:  config.ASROutput{Format: "srt", Path: outPath},
			},
			Runner: runner,
		}, audio, dir
	}

	for _, tc := range []struct {
		name    string
		outPath string
		setup   func(outDir string)
	}{
		{
			name:    "path escape with ..",
			outPath: "{out}/../secret.srt",
		},
		{
			name:    "absolute path outside outDir",
			outPath: outsideFile,
		},
		{
			name:    "symlink escaping outDir",
			outPath: "{out}/sub.srt",
			setup: func(outDir string) {
				_ = os.Symlink(outsideFile, filepath.Join(outDir, "sub.srt"))
			},
		},
		{
			name:    "symlink inside outDir",
			outPath: "{out}/link.srt",
			setup: func(outDir string) {
				realFile := filepath.Join(outDir, "real.srt")
				_ = os.WriteFile(realFile, []byte("1\n00:00:00,000 --> 00:00:01,000\nok\n"), 0o600)
				_ = os.Symlink(realFile, filepath.Join(outDir, "link.srt"))
			},
		},
		{
			name:    "directory instead of file",
			outPath: "{out}/dir.srt",
			setup: func(outDir string) {
				_ = os.Mkdir(filepath.Join(outDir, "dir.srt"), 0o700)
			},
		},
		{
			name:    "FIFO special file",
			outPath: "{out}/fifo.srt",
			setup: func(outDir string) {
				_ = syscall.Mkfifo(filepath.Join(outDir, "fifo.srt"), 0o600)
			},
		},
		{
			name:    "exceeds 32 MiB",
			outPath: "{out}/huge.srt",
			setup: func(outDir string) {
				f, err := os.Create(filepath.Join(outDir, "huge.srt"))
				if err == nil {
					_ = f.Truncate(MaxOutputBytes + 1)
					_ = f.Close()
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, audio, dir := newCmd(tc.outPath, tc.setup)
			_, err := c.Transcribe(ctx, audio, dir, "")
			if cls, ok := errclass.ClassOf(err); !ok || cls != errclass.ClassPermanent {
				t.Errorf("%s: expected permanent error, got %v", tc.name, err)
			}
		})
	}
}

func TestCommandFailuresAndNoResult(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	audio := filepath.Join(dir, "a.m4a")
	_ = os.WriteFile(audio, []byte("A"), 0o600)
	bin := filepath.Join(dir, "cmd")
	_ = os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)

	// 非 0 結束碼 -> permanent
	cExit := &Client{
		Provider: config.ASRProvider{
			ID: "ex", Type: config.ASRTypeCommand, Command: []string{bin}, Output: config.ASROutput{Format: "srt", Path: "{out}/a.srt"},
		},
		Runner: &stubRunner{fn: func(context.Context, toolexec.Cmd) (toolexec.Result, error) {
			return toolexec.Result{ExitCode: 2}, nil
		}},
	}
	if _, err := cExit.Transcribe(ctx, audio, dir, ""); err == nil {
		if cls, ok := errclass.ClassOf(err); !ok || cls != errclass.ClassPermanent {
			t.Errorf("exit 2 = %v", err)
		}
	} else if cls, ok := errclass.ClassOf(err); !ok || cls != errclass.ClassPermanent {
		t.Errorf("exit 2 = %v", err)
	}

	// 全部被幻覺過濾掉 -> ErrNoResult
	cEmpty := &Client{
		Provider: config.ASRProvider{
			ID: "em", Type: config.ASRTypeCommand, Command: []string{bin}, Output: config.ASROutput{Format: "whisperx-json", Path: "{out}/a.json"},
		},
		Runner: &stubRunner{fn: func(_ context.Context, cmd toolexec.Cmd) (toolexec.Result, error) {
			_ = os.WriteFile(filepath.Join(cmd.Dir, "a.json"), []byte(`{"segments":[{"start":0,"end":1,"text":"x","no_speech_prob":0.9,"compression_ratio":3.0}]}`), 0o600)
			return toolexec.Result{}, nil
		}},
	}
	if _, err := cEmpty.Transcribe(ctx, audio, dir, ""); !errors.Is(err, errclass.ErrNoResult) {
		t.Errorf("all filtered = %v, want ErrNoResult", err)
	}
}

func TestCacheIdentityTracksEnvAndExecutableWithoutLeakingSecrets(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	binA := filepath.Join(dirA, "whisperx")
	binB := filepath.Join(dirB, "whisperx")
	_ = os.WriteFile(binA, []byte("#!/bin/sh\n"), 0o755)
	_ = os.WriteFile(binB, []byte("#!/bin/sh\necho v2\n"), 0o755)

	makeClient := func(modelVal, binPath string) *Client {
		return &Client{
			Provider: config.ASRProvider{
				ID:           "wx",
				Type:         config.ASRTypeCommand,
				Command:      []string{"whisperx", "{audio}"},
				Output:       config.ASROutput{Format: "srt", Path: "{out}/a.srt"},
				EnvAllowlist: []string{"WX_MODEL", "WX_SECRET"},
			},
			Env: map[string]string{
				"WX_MODEL":  modelVal,
				"WX_SECRET": "super-secret-token-value",
				"IGNORED":   "ignored-value",
			},
			LookPath: func(string) (string, error) { return binPath, nil },
		}
	}

	id1 := makeClient("small", binA).CacheIdentity()
	id2 := makeClient("large", binA).CacheIdentity()
	id3 := makeClient("small", binB).CacheIdentity()
	if id1 == id2 {
		t.Error("改變 allowlist 環境變數值後 CacheIdentity 應改變")
	}
	if id1 == id3 {
		t.Error("改變解析後的執行檔後 CacheIdentity 應改變")
	}
	if strings.Contains(id1, "super-secret-token-value") || strings.Contains(id1, binA) {
		t.Errorf("CacheIdentity 不得包含環境變數明文或路徑：%q", id1)
	}
}
