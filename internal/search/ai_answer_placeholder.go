package search

import "strings"

func answerPlaceholderText(answer string) string {
	return strings.Trim(strings.TrimSpace(answer), "\"'`.,;:!?，。；：！？、（）()[]{}")
}

// IsUncertainAnswerPlaceholder identifies a legacy no-answer element. It is
// not usable as a slot in an otherwise ordered, structured answer vector.
func IsUncertainAnswerPlaceholder(answer string) bool {
	text := answerPlaceholderText(answer)
	switch text {
	case "不确定", "无法确定", "不清楚", "不太确定", "不知道":
		return true
	}
	return strings.EqualFold(text, "NO_ANSWER")
}

// IsUnsafeAnswerPlaceholder preserves the existing explicit-refusal handling.
func IsUnsafeAnswerPlaceholder(answer string) bool {
	text := answerPlaceholderText(answer)
	switch text {
	case "无法回答", "不能回答", "不便回答", "拒绝回答", "无法提供答案":
		return true
	}
	return strings.Contains(text, "不能提供") || strings.Contains(text, "无法提供")
}
