package service

import (
	"strings"
	"testing"
)

// 协议版本只读对比（D04 / B1）的判据。
//
// 为什么需要它：`GET /admin/agreements/releases` 只给列表（且 Omit("body")），
// `GET /admin/agreements/releases/:id` 只给单版本全文。管理员要回答
// 「v1.2 比 v1.1 改了什么、用户这次重新同意的是哪些内容」时，得自己开两个
// 标签页肉眼比对 —— 既慢又容易漏。
//
// 本函数只做**行级**对比（按行切分 + 最长公共子序列），不做字符级 diff：
// 协议正文是按段落写的，行级差异已经足够定位改动；字符级 diff 会让
// 一份 200 行的协议产出一个没有人读的字符矩阵。
//
// ⚠️ 只读、不写库、不产生发布动作 —— 它服务于「看清差异」，不服务于「改协议」。

// 相同版本 → 零变更，且必须如实返回「没有差异」而不是报错。
//
// 这条是给「管理员手滑点了两次同一个版本」准备的：报错会让他以为系统坏了。
func TestDiffAgreementBodyIdenticalVersionsHaveNoChanges(t *testing.T) {
	body := "第一段：用户应遵守平台规则。\n第二段：我们只在排障时收集必要日志。"
	result := DiffAgreementBody(body, body)
	if len(result.Changes) != 0 {
		t.Fatalf("changes = %d, want 0 for identical bodies: %+v", len(result.Changes), result.Changes)
	}
	if result.Added != 0 || result.Removed != 0 {
		t.Fatalf("added/removed = %d/%d, want 0/0", result.Added, result.Removed)
	}
}

// 新增一行 → 必须报成 added，且带该行在两个版本中的行号。
//
// 断言行号而不只是「有一处变更」：管理员要据此跳转到具体位置，
// 只说「有 1 处变更」等于没说。
func TestDiffAgreementBodyReportsAddedLine(t *testing.T) {
	oldBody := "第一段。\n第二段。"
	newBody := "第一段。\n第二段。\n第三段：新增的日志留存说明。"
	result := DiffAgreementBody(oldBody, newBody)

	if len(result.Changes) != 1 {
		t.Fatalf("changes = %d, want 1: %+v", len(result.Changes), result.Changes)
	}
	change := result.Changes[0]
	if change.Kind != AgreementDiffAdded {
		t.Fatalf("kind = %q, want %q", change.Kind, AgreementDiffAdded)
	}
	if change.NewLine != 3 {
		t.Fatalf("newLine = %d, want 3", change.NewLine)
	}
	if change.OldLine != 0 {
		t.Fatalf("oldLine = %d, want 0 for a pure insertion", change.OldLine)
	}
	if !strings.Contains(change.Text, "日志留存说明") {
		t.Fatalf("text = %q, want the added line content", change.Text)
	}
	if result.Added != 1 || result.Removed != 0 {
		t.Fatalf("added/removed = %d/%d, want 1/0", result.Added, result.Removed)
	}
}

// 删除一行 → removed，oldLine 有值、newLine 为 0。
func TestDiffAgreementBodyReportsRemovedLine(t *testing.T) {
	oldBody := "第一段。\n第二段：将被删除。\n第三段。"
	newBody := "第一段。\n第三段。"
	result := DiffAgreementBody(oldBody, newBody)

	if len(result.Changes) != 1 {
		t.Fatalf("changes = %d, want 1: %+v", len(result.Changes), result.Changes)
	}
	change := result.Changes[0]
	if change.Kind != AgreementDiffRemoved {
		t.Fatalf("kind = %q, want %q", change.Kind, AgreementDiffRemoved)
	}
	if change.OldLine != 2 {
		t.Fatalf("oldLine = %d, want 2", change.OldLine)
	}
	if change.NewLine != 0 {
		t.Fatalf("newLine = %d, want 0 for a pure deletion", change.NewLine)
	}
	if result.Removed != 1 || result.Added != 0 {
		t.Fatalf("added/removed = %d/%d, want 0/1", result.Added, result.Removed)
	}
}

// 一行被改写 → 必须表现为「一删一增」两条，而不是一条含糊的「变更」。
//
// 这是行级 diff 的固有语义，必须让调用方看见：界面上要能把旧行标红、
// 新行标绿。把改写折叠成一条 modified，界面就没法并排显示前后文。
func TestDiffAgreementBodyRewrittenLineBecomesRemovePlusAdd(t *testing.T) {
	oldBody := "第一段。\n联系我们：support@old.example\n第三段。"
	newBody := "第一段。\n联系我们：support@new.example\n第三段。"
	result := DiffAgreementBody(oldBody, newBody)

	if len(result.Changes) != 2 {
		t.Fatalf("changes = %d, want 2 (one removal + one addition): %+v", len(result.Changes), result.Changes)
	}
	var removed, added bool
	for _, change := range result.Changes {
		switch change.Kind {
		case AgreementDiffRemoved:
			removed = true
			if !strings.Contains(change.Text, "old.example") {
				t.Fatalf("removed text = %q, want the old line", change.Text)
			}
		case AgreementDiffAdded:
			added = true
			if !strings.Contains(change.Text, "new.example") {
				t.Fatalf("added text = %q, want the new line", change.Text)
			}
		default:
			t.Fatalf("unexpected kind %q", change.Kind)
		}
	}
	if !removed || !added {
		t.Fatalf("changes = %+v, want both a removal and an addition", result.Changes)
	}
	if result.Added != 1 || result.Removed != 1 {
		t.Fatalf("added/removed = %d/%d, want 1/1", result.Added, result.Removed)
	}
}

// 未变更的行不得出现在 changes 里 —— 否则「有差异」这个信号被稀释成噪音。
//
// 这条最容易漏：很多 diff 实现会把上下文行也塞进结果，于是 200 行的协议
// 改了 1 行也返回 200 条。本函数只回变更行，上下文由调用方自己按行号取。
func TestDiffAgreementBodyOmitsUnchangedLines(t *testing.T) {
	oldBody := "A\nB\nC\nD\nE"
	newBody := "A\nB\nC\nD\nE\nF"
	result := DiffAgreementBody(oldBody, newBody)

	if len(result.Changes) != 1 {
		t.Fatalf("changes = %d, want only the single added line: %+v", len(result.Changes), result.Changes)
	}
	if strings.Contains(result.Changes[0].Text, "\n") {
		t.Fatalf("change text must be one line, got %q", result.Changes[0].Text)
	}
}

// 中间插入一行 -> 只有那一行是新增，其余行不得被标成变更。
//
// 这条是**必须存在**的：本文件原有的「新增行」用例把新行放在末尾，
// 而位置对齐（old[i] vs new[i]）在末尾插入时恰好也能得到正确结果 ——
// 实测把 LCS 换成位置对齐，那些用例依然全绿。中间插入才能区分二者：
// 位置对齐会把插入点之后的每一行都报成「改了」，一次插入 = 全文标红。
func TestDiffAgreementBodyInsertionInMiddleDoesNotCascade(t *testing.T) {
	oldBody := "A\nB\nC\nD"
	newBody := "A\nB\nX\nC\nD"
	result := DiffAgreementBody(oldBody, newBody)

	if result.Added != 1 || result.Removed != 0 {
		t.Fatalf("added/removed = %d/%d, want 1/0 —一次中间插入不应级联", result.Added, result.Removed)
	}
	if len(result.Changes) != 1 {
		t.Fatalf("changes = %d, want exactly 1: %+v", len(result.Changes), result.Changes)
	}
	if result.Changes[0].Kind != AgreementDiffAdded || result.Changes[0].Text != "X" {
		t.Fatalf("change = %+v, want the single added line X", result.Changes[0])
	}
	if result.Changes[0].NewLine != 3 {
		t.Fatalf("newLine = %d, want 3", result.Changes[0].NewLine)
	}
}

// 中间删除一行 -> 只有那一行是删除，其余不得级联。
func TestDiffAgreementBodyDeletionInMiddleDoesNotCascade(t *testing.T) {
	oldBody := "A\nB\nX\nC\nD"
	newBody := "A\nB\nC\nD"
	result := DiffAgreementBody(oldBody, newBody)

	if result.Added != 0 || result.Removed != 1 {
		t.Fatalf("added/removed = %d/%d, want 0/1", result.Added, result.Removed)
	}
	if len(result.Changes) != 1 || result.Changes[0].Text != "X" {
		t.Fatalf("changes = %+v, want exactly the removed line X", result.Changes)
	}
	if result.Changes[0].OldLine != 3 {
		t.Fatalf("oldLine = %d, want 3", result.Changes[0].OldLine)
	}
}

// 空正文边界：两个都空 → 无变更；一边空 → 全增或全删，不 panic。
func TestDiffAgreementBodyHandlesEmptyBodies(t *testing.T) {
	if r := DiffAgreementBody("", ""); len(r.Changes) != 0 {
		t.Fatalf("changes = %d, want 0 for two empty bodies", len(r.Changes))
	}
	r := DiffAgreementBody("", "第一段。")
	if r.Added != 1 || len(r.Changes) != 1 {
		t.Fatalf("added=%d changes=%d, want 1/1 for empty→one line", r.Added, len(r.Changes))
	}
	r = DiffAgreementBody("第一段。", "")
	if r.Removed != 1 || len(r.Changes) != 1 {
		t.Fatalf("removed=%d changes=%d, want 1/1 for one line→empty", r.Removed, len(r.Changes))
	}
}

// 行尾空白差异不算变更，但行内容差异算。
//
// Windows 上编辑过的正文常带 \r；把它当成变更会让「其实没改」显示成整篇全改。
func TestDiffAgreementBodyNormalizesLineEndings(t *testing.T) {
	oldBody := "第一段。\n第二段。"
	newBody := "第一段。\r\n第二段。\r\n"
	result := DiffAgreementBody(oldBody, newBody)
	if len(result.Changes) != 0 {
		t.Fatalf("changes = %d, want 0 when only line endings differ: %+v", len(result.Changes), result.Changes)
	}
}
