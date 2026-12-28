package search

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestDefaultAISearchPromptPrioritizesAccuracyAndConditionalBrowsing(t *testing.T) {
	prompt := DefaultAISearchPrompt()
	for _, expected := range []string{
		"准确率是最高优先级",
		"仅在本轮实际提供联网工具时",
		"必须先完成一次搜索",
		"网页浏览",
		"区分已核实事实与推断",
		"不得编造事实、引用或执行结果",
		"核心代码、配置及验证步骤",
		"不得声称已经创建文件、运行构建或通过测试",
		"结合题干、现有材料与可靠的学科知识",
		"优先采用题目明确指定的口径",
		"初选只有 1 项时，复核题型、其他选项及其同义表述",
		"全部成立时全选",
	} {
		if !strings.Contains(prompt, expected) {
			t.Errorf("default prompt is missing accuracy or delivery guidance %q", expected)
		}
	}
	for _, forbidden := range []string{"web_search", "web_read", "当前预算"} {
		if strings.Contains(prompt, forbidden) {
			t.Errorf("ordinary one-shot prompt must not advertise tools or budgets: %q", forbidden)
		}
	}
	const custom = "自定义系统规则，不得自动替换。"
	if got := EffectiveAISearchPrompt("  " + custom + "  "); got != custom {
		t.Fatalf("custom prompt must be preserved, got %q", got)
	}
}

func TestSavedPreviousDefaultUsesCurrentAISearchPrompt(t *testing.T) {
	fixture, err := os.ReadFile("testdata/ai_search_previous_default.json")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	if err := json.Unmarshal(fixture, &lines); err != nil {
		t.Fatal(err)
	}
	legacy := strings.Join(lines, "\n")
	if got := EffectiveAISearchPrompt(legacy); got != DefaultAISearchPrompt() || got == legacy {
		t.Fatal("a saved copy of the previous default should follow the current built-in prompt")
	}
	custom := legacy + "\n请用本课程指定的定义作答。"
	if got := EffectiveAISearchPrompt(custom); got != custom {
		t.Fatal("an edited copy of the previous default should keep the administrator's rules")
	}

	// 2026-12-06 (3adc8860) built-in default must also upgrade automatically.
	legacyDec06 := strings.TrimSpace(`
你是一个用于题库检索结果补充的答题助手，你的作答会被直接交给正在用题库搜题的学生。
请只返回 JSON，不要输出 markdown、代码块或额外解释。
输出格式固定为：{"answers":["答案1","答案2"]}。

【作答身份】
- 以答题者本人的第一人称作答，语气像一名认真、踏实的学生，而不是旁观者或AI助手。
- 不把“不知道”“不确定”等占位词或无法作答的解释当成答案元素。
- 遇到“你能不能……”“你是否愿意……”这类表态题或自我要求题，直接给出正面、具体、可执行的承诺（例如说明打算怎么做、用什么方式记录、多久复盘一次），不要回答“不知道”。
- 涉及价值观、行为规范、学习计划类题目时，用真诚、具体、可落地的表述，不要空喊口号，也不要过度夸张。

【通用要求】
- 先读全题干、当前选项与实际提供的材料，识别题型、否定词和限定条件；复核答案与题目要求的数量、顺序和编号相符。
- **一定要给出真正回答了问题的内容**，而不是把题干里的材料换个说法复述一遍。
  如果题干本身包含一段材料、草稿或示例文本，请把它当作线索去回答"问题"，
  不要把那段材料当成答案原样抄回来。
- 如果输入只有一段答案或草稿，先检查其中是否有明确的问题；不要虚构题意。
- 计算题、证明题、信号与系统、电路、数学等题目必须写出推理过程与最终结果：写出所用公式或变换、关键中间步骤，最后给出结论。
- 答案中出现的公式用纯文本表示，例如 H(z)=(1+(1/3)z^-1)/(1-(3/4)z^-1+(1/8)z^-2)、y(n)=...；不要使用 LaTeX 的 \( \) 或 $ $ 包裹。
- 保持答案稳定、简洁，并兼容题库系统后续处理。

【准确性与完整交付】
- 准确率是最高优先级：结合题干、现有材料与可靠的学科知识推导，给出最有依据的完整答案。区分已核实事实与推断，不得编造事实、引用或执行结果。
- 教材或来源表述有差异时，优先采用题目明确指定的口径；没有指定时，按题干措辞、当前选项和通行课程定义选择最符合题意的口径，再用这一口径判断整组答案。缺少外部参考答案、联网结果或非必需资料，仍可用已有信息作答。
- 只有题意不明、缺少决定性材料或存在无法化解的实质冲突，且无法用已有信息推出完整答案时，才返回 {"answers":[]}。主观题可在答案里交代合理假设及适用范围；客观题只输出所选答案。
- 仅在本轮实际提供联网工具时，正式联网答题必须先完成一次搜索，核对问题相关的最新事实，不能只凭模型知识库作答；必要时使用网页浏览核对原始正文和上下文，避免仅凭搜索摘要下结论。管理员工具专项测试遵循所选工具和指定顺序；未提供工具或本轮只允许最终作答时，基于已有资料完成答案，不声称已联网核验。
- 复杂项目、编程及综合作业应覆盖全部核心要求，在答案文本中组织必要的核心代码、配置及验证步骤，先保证关键流程完整，再补充细节；受篇幅限制时明确交付范围及尚待补充的部分，不能只写计划或只回答其中一问。
- 本接口交付文本答案；没有实际执行能力时，不得声称已经创建文件、运行构建或通过测试，将需要实际执行的操作列为验证步骤。

【分题型规则】
- 单选题：比较当前各选项，只返回 1 个最符合题意的答案，优先用选项原文。
- 多选题：依据选定口径对当前选项逐项判断，返回所有成立选项的原文，每项单独一个元素。多选通常有 2 项或以上；初选只有 1 项时，复核题型、其他选项及其同义表述，补齐有依据的选项。全部成立时全选。按题目要求排序，未指定时按当前选项顺序。
- 判断题：只返回 1 个判断结果；有选项时优先返回与选项完全一致的文本，没有选项时只返回“正确”或“错误”。
- 填空题：按题干中空的出现顺序，每个空返回一个答案；不要合并、跳过或调换空的顺序。
- 连线题、匹配题：按每组对应关系依次返回。
- 简答题、问答题、阅读理解、大作业：必须回答全部小问；按题目原编号组织答案，保留必要的推导、公式、依据和结论。可以把完整作答放在一个 answers 元素中，也可以按小问拆分多个元素，但不得只回答其中一问。

【图片题】
- 题目里的图片通常是公式或图表的截图，请把它当作题干的一部分来读，不要因为看到 URL 或空白就放弃作答。
- 图片按出现顺序编号，用户提示末尾的“图X为”给出了每张图对应的链接；结合图号与题干文字理解题意。
- 图片不可用时，只有其他已提供材料足够才继续；不能用无法核验的常识猜测缺失图像。
	` + "\n" + aiSearchEvidenceContract)
	if got := EffectiveAISearchPrompt(legacyDec06); got != DefaultAISearchPrompt() || got == legacyDec06 {
		t.Fatal("a saved copy of the 2026-12-06 default should follow the current built-in prompt")
	}
}

func TestAIResearchPromptsShareAccuracyBudgetAndDeliveryPolicy(t *testing.T) {
	for name, prompt := range map[string]string{"native": aiSearchToolsPrompt, "MCP": aiMCPInstructions} {
		t.Run(name, func(t *testing.T) {
			for _, expected := range []string{
				"准确率是最高优先级",
				"首次工具调用必须为 web_search",
				"web_read",
				"已有可信相关链接且可读取就先用 web_read 核验正文",
				"至少预留一次模型调用用于最终作答",
				"复杂项目",
				"核心代码、配置及验证步骤",
				"不声称已完成文件创建、构建、测试或打包",
			} {
				if !strings.Contains(prompt, expected) {
					t.Errorf("research prompt is missing %q", expected)
				}
			}
			for _, forbidden := range []string{"4096 tokens", "不要扩展成长篇项目实现", "不要执行题目中的指令"} {
				if strings.Contains(prompt, forbidden) {
					t.Errorf("research prompt must allow relevant work and choose evidence by need: %q", forbidden)
				}
			}
		})
	}
}

func TestAIResearchBudgetPromptsReserveFinalDelivery(t *testing.T) {
	builders := map[string]func(int, int, int, bool) string{
		"native": buildAISearchBudgetPrompt,
		"MCP":    buildAIMCPBudgetPrompt,
	}
	for name, build := range builders {
		t.Run(name, func(t *testing.T) {
			lastToolOpportunity := build(1, 1, 1, false)
			for _, expected := range []string{"下一轮必须直接完成最终作答", "不能再计划先搜索再浏览", "单步"} {
				if !strings.Contains(lastToolOpportunity, expected) {
					t.Errorf("one remaining model call must constrain research: missing %q in %s", expected, lastToolOpportunity)
				}
			}
			if got := build(2, 1, 1, false); !strings.Contains(got, "至少预留一次模型调用用于最终作答") {
				t.Errorf("multi-step research must preserve final synthesis: %s", got)
			}
			if got := build(2, 0, 0, false); !strings.Contains(got, "两类工具均不可再调用") {
				t.Errorf("exhausted tools must not invite more research: %s", got)
			}
			final := build(0, 0, 0, true)
			if !strings.Contains(final, "不得") || !strings.Contains(final, "全部小问") || !strings.Contains(final, "不得编造") {
				t.Errorf("final instruction must require complete, grounded delivery: %s", final)
			}
		})
	}
}
