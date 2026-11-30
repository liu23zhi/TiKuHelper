package service

import "strings"

// 协议正文的行级只读对比（D04 / B1）。
//
// # 为什么是行级而不是字符级
//
// 协议正文按段落写，一处改动通常就是一行（或几行）。行级差异已经足够让
// 管理员回答「用户这次重新同意的是哪些内容」；字符级 diff 会让一份 200 行的
// 协议产出一个没人愿意读的字符矩阵。
//
// # 为什么用 LCS 而不是「逐行对齐后比」
//
// 逐行对齐（old[i] vs new[i]）在中间插入一行之后会让后面所有行都显示成
// 「改了」—— 一次插入 = 全文标红，正是最没用的那种 diff。LCS 能识别出
// 「中间多了一行、其余没动」。
//
// # 只读
//
// 本文件不碰数据库、不产生发布动作。它服务于「看清差异」，不服务于「改协议」。

// AgreementDiffAdded / AgreementDiffRemoved 是变更行的两种取值。
//
// 刻意没有 "modified"：改写表现为「一删一增」，让界面能把旧行标红、新行标绿。
// 折叠成一条 modified 会让并排显示失去前后文。
const (
	AgreementDiffAdded   = "added"
	AgreementDiffRemoved = "removed"
)

// AgreementDiffLine 是一处变更。
type AgreementDiffLine struct {
	Kind string `json:"kind"`
	// OldLine / NewLine 是 1 基行号；纯新增行 OldLine=0，纯删除行 NewLine=0。
	//
	// 为什么要给行号：管理员据此跳转到具体位置。「有 1 处变更」这种信息
	// 等于没说 —— 200 行的正文里还得自己找。
	OldLine int    `json:"old_line,omitempty"`
	NewLine int    `json:"new_line,omitempty"`
	Text    string `json:"text"`
}

// AgreementDiff 是一次对比的结果。
type AgreementDiff struct {
	Changes []AgreementDiffLine `json:"changes"`
	// Added / Removed 是计数，方便调用方直接展示「+2 −1」。
	Added   int `json:"added"`
	Removed int `json:"removed"`
}

// DiffAgreementBody 对比两份协议正文，返回**只有变更行**的结果。
//
// 未变更的行不进 Changes：把上下文行也塞进来会让「有差异」这个信号被稀释 ——
// 200 行的协议改 1 行却返回 200 条，界面和人都无法用。上下文由调用方按行号自取。
func DiffAgreementBody(oldBody, newBody string) AgreementDiff {
	// 行尾统一：Windows 上编辑过的正文常带 \r，把它当变更会让
	// 「其实没改」显示成整篇全改。
	oldLines := splitAgreementLines(oldBody)
	newLines := splitAgreementLines(newBody)

	// LCS 表：lcs[i][j] = oldLines[i:] 与 newLines[j:] 的最长公共子序列长度。
	// 自后向前填，回溯时正向走，行号天然递增。
	lcs := make([][]int, len(oldLines)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(newLines)+1)
	}
	for i := len(oldLines) - 1; i >= 0; i-- {
		for j := len(newLines) - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}

	result := AgreementDiff{Changes: []AgreementDiffLine{}}
	i, j := 0, 0
	for i < len(oldLines) && j < len(newLines) {
		if oldLines[i] == newLines[j] {
			i++
			j++
			continue
		}
		// 先输出删除再输出新增：界面按顺序渲染时，读者会看到
		// 「旧行在前、新行在后」，与阅读顺序一致。
		if lcs[i+1][j] >= lcs[i][j+1] {
			result.Changes = append(result.Changes, AgreementDiffLine{
				Kind: AgreementDiffRemoved, OldLine: i + 1, Text: oldLines[i],
			})
			result.Removed++
			i++
			continue
		}
		result.Changes = append(result.Changes, AgreementDiffLine{
			Kind: AgreementDiffAdded, NewLine: j + 1, Text: newLines[j],
		})
		result.Added++
		j++
	}
	// 收尾：一侧走完后另一侧的剩余行都是变更。
	for ; i < len(oldLines); i++ {
		result.Changes = append(result.Changes, AgreementDiffLine{
			Kind: AgreementDiffRemoved, OldLine: i + 1, Text: oldLines[i],
		})
		result.Removed++
	}
	for ; j < len(newLines); j++ {
		result.Changes = append(result.Changes, AgreementDiffLine{
			Kind: AgreementDiffAdded, NewLine: j + 1, Text: newLines[j],
		})
		result.Added++
	}
	return result
}

// splitAgreementLines 按行切分并丢弃末尾空行。
//
// 为什么要丢掉末尾空行：`"a\nb"` 与 `"a\nb\n"` 是同一份正文的两种写法
// （编辑器是否补末尾换行）。把它当变更会报「新增一个空行」，纯噪音。
func splitAgreementLines(body string) []string {
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	normalized = strings.TrimRight(normalized, "\n")
	if normalized == "" {
		return nil
	}
	return strings.Split(normalized, "\n")
}
