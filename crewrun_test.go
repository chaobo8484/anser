package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestValidateRun 验证启动前校验能抓出常见错误。
//
// 这些错误在 Start 里也会被发现，但那是「跑起来之后」——
// 界面需要在点击之前就告诉用户。
func TestValidateRun(t *testing.T) {
	t.Run("合法请求没有问题", func(t *testing.T) {
		problems := (&CrewService{}).ValidateRun(StartRequest{
			Goal: "做一件事",
			Tasks: []StartTask{
				{Name: "甲", Prompt: "写 a"},
				{Name: "乙", Prompt: "写 b", DependsOn: []string{"甲"}},
			},
		})
		if len(problems) != 0 {
			t.Errorf("不该有问题: %v", problems)
		}
	})

	t.Run("空目标", func(t *testing.T) {
		problems := (&CrewService{}).ValidateRun(StartRequest{Tasks: []StartTask{{Name: "甲"}}})
		if len(problems) == 0 || !strings.Contains(problems[0], "目标") {
			t.Errorf("应该报目标为空: %v", problems)
		}
	})

	t.Run("重名", func(t *testing.T) {
		problems := (&CrewService{}).ValidateRun(StartRequest{
			Goal: "x",
			Tasks: []StartTask{
				{Name: "甲"}, {Name: "甲"},
			},
		})
		if len(problems) == 0 || !strings.Contains(strings.Join(problems, " "), "重复") {
			t.Errorf("应该报重名: %v", problems)
		}
	})

	t.Run("悬空依赖", func(t *testing.T) {
		problems := (&CrewService{}).ValidateRun(StartRequest{
			Goal: "x",
			Tasks: []StartTask{
				{Name: "甲", DependsOn: []string{"不存在"}},
			},
		})
		if len(problems) == 0 || !strings.Contains(strings.Join(problems, " "), "不存在") {
			t.Errorf("应该报悬空依赖: %v", problems)
		}
	})

	t.Run("自己依赖自己", func(t *testing.T) {
		problems := (&CrewService{}).ValidateRun(StartRequest{
			Goal: "x",
			Tasks: []StartTask{
				{Name: "甲", DependsOn: []string{"甲"}},
			},
		})
		if len(problems) == 0 || !strings.Contains(strings.Join(problems, " "), "自己") {
			t.Errorf("应该报自依赖: %v", problems)
		}
	})

	t.Run("环", func(t *testing.T) {
		problems := (&CrewService{}).ValidateRun(StartRequest{
			Goal: "x",
			Tasks: []StartTask{
				{Name: "甲", DependsOn: []string{"乙"}},
				{Name: "乙", DependsOn: []string{"甲"}},
			},
		})
		if len(problems) == 0 {
			t.Error("环应该被发现")
		}
	})

	t.Run("没有任务不算错误", func(t *testing.T) {
		// 空任务列表是合法的：Start 会退化成单节点。
		problems := (&CrewService{}).ValidateRun(StartRequest{Goal: "x"})
		if len(problems) != 0 {
			t.Errorf("空任务列表不该报错: %v", problems)
		}
	})
}

// TestEnv 验证环境事实被正确读出。
func TestEnv(t *testing.T) {
	t.Run("git 仓库", func(t *testing.T) {
		root := t.TempDir()
		setupRepo(t, root)

		svc := NewCrewService()
		svc.repoRoot = root

		env := svc.Env()
		if !env.IsGit {
			t.Error("应该是 git 仓库")
		}
		if !env.HasCommit {
			t.Error("有提交时 HasCommit 应该为 true")
		}
		if env.Branch == "" {
			t.Error("应该能读出分支名")
		}
		if env.Dirty {
			t.Error("刚提交完不该是脏的")
		}
	})

	t.Run("脏工作区", func(t *testing.T) {
		root := t.TempDir()
		setupRepo(t, root)
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		svc := NewCrewService()
		svc.repoRoot = root

		if !svc.Env().Dirty {
			t.Error("改过已跟踪文件应该报告脏")
		}
	})

	t.Run("空仓库", func(t *testing.T) {
		root := t.TempDir()
		if _, err := gitOutput(root, "init"); err != nil {
			t.Fatal(err)
		}

		svc := NewCrewService()
		svc.repoRoot = root

		env := svc.Env()
		if !env.IsGit {
			t.Error("git init 之后应该是 git 仓库")
		}
		if env.HasCommit {
			t.Error("没有提交时 HasCommit 应该是 false")
		}
	})

	t.Run("非 git", func(t *testing.T) {
		svc := NewCrewService()
		svc.repoRoot = t.TempDir()

		env := svc.Env()
		if env.IsGit {
			t.Error("普通目录不该是 git 仓库")
		}
		if env.Dir == "" {
			t.Error("应该返回目录路径")
		}
	})
}

// TestSetWorkDir 验证工作目录切换。
func TestSetWorkDir(t *testing.T) {
	svc := NewCrewService()

	target := t.TempDir()
	if err := svc.SetWorkDir(target); err != nil {
		t.Fatalf("切换失败: %v", err)
	}

	abs, _ := filepath.Abs(target)
	if svc.repoRoot != abs {
		t.Errorf("目录没被更新: %s", svc.repoRoot)
	}

	// 不存在的目录要拒绝，而不是默默接受 ——
	// 接受的话，第一次运行会在建工作区时才失败，错误指向别处。
	if err := svc.SetWorkDir(filepath.Join(target, "nope")); err == nil {
		t.Error("不存在的目录应该被拒绝")
	}

	// 文件不是目录
	f := filepath.Join(target, "file.txt")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetWorkDir(f); err == nil {
		t.Error("文件路径应该被拒绝")
	}
}

// TestModels 验证模型列表被解析。
//
// 不依赖本机装了 opencode：查不到时返回空列表，不该崩。
func TestModels(t *testing.T) {
	svc := NewCrewService()
	opts := svc.Models()

	// 只断言结构合法，不断言数量 —— 数量因机器而异。
	for _, m := range opts {
		if m.ID == "" {
			t.Error("模型 ID 不该为空")
		}
		if !strings.Contains(m.ID, "/") {
			t.Errorf("模型 ID 应该带 provider 前缀: %q", m.ID)
		}
		if m.Label == "" {
			t.Errorf("模型 %q 没有标签", m.ID)
		}
	}

	// 免费模型应该排在前面
	if len(opts) > 1 {
		seenPaid := false
		for _, m := range opts {
			if !m.Free {
				seenPaid = true
			} else if seenPaid {
				t.Error("免费模型应该排在付费模型前面")
				break
			}
		}
	}
	t.Logf("发现 %d 个模型", len(opts))
}

// TestModelLabel 验证标签提炼。
func TestModelLabel(t *testing.T) {
	cases := map[string]string{
		"magpie/trae-cn/deepseek-v4.1-flash-max": "deepseek-v4.1-flash-max",
		"opencode/deepseek-v4.1-flash-free":      "deepseek-v4.1-flash-free",
		"plain":                                  "plain",
	}
	for id, want := range cases {
		if got := modelLabel(id); got != want {
			t.Errorf("modelLabel(%q) = %q，期望 %q", id, got, want)
		}
	}
}
