package service

import (
	"errors"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

// TODO.md §16.4 第一项：规则必须能声明处置动作，且默认是「人工复核」。
//
// 默认值的方向性很重要：新建规则漏填动作时必须是 manual，不能是 approve ——
// 后者等于「默认自动发钱」，一次表单漏填就会变成资金事故。

func TestReviewRebateRuleActionDefaultsToManual(t *testing.T) {
	db := newReviewRebateTestDB(t)
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)

	rule, err := CreateReviewRebateRuleWithDB(db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 1, MaxStars: 5, MinContentScore: 1, MaxContentScore: 10, Amount: 0.5,
	})
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}
	if rule.Action != entity.ReviewRebateRuleActionManual {
		t.Fatalf("action = %q, want %q for an omitted action", rule.Action, entity.ReviewRebateRuleActionManual)
	}

	// 回读同样必须是 manual：只靠 DB default 的话，老库（列由迁移补上、
	// 没有默认值）会读回空串，自动处置判定就会把空串当成「未知动作」。
	rules, err := ListReviewRebateRulesWithDB(db, program.ID)
	if err != nil {
		t.Fatalf("list rules: %v", err)
	}
	if len(rules) != 1 || rules[0].Action != entity.ReviewRebateRuleActionManual {
		t.Fatalf("reloaded action = %q, want manual", rules[0].Action)
	}
}

func TestReviewRebateRuleActionRejectsUnknownValue(t *testing.T) {
	db := newReviewRebateTestDB(t)
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)

	_, err := CreateReviewRebateRuleWithDB(db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 1, MaxStars: 5, MinContentScore: 1, MaxContentScore: 10,
		Amount: 0.5, Action: "bogus",
	})
	if !errors.Is(err, ErrReviewRebateInvalidInput) {
		t.Fatalf("err = %v, want ErrReviewRebateInvalidInput for an unknown action", err)
	}
}

func TestReviewRebateRuleRejectRequiresUserFacingReason(t *testing.T) {
	db := newReviewRebateTestDB(t)
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)

	// 自动驳回要告诉用户为什么，空理由等于「系统无故拒绝」。
	_, err := CreateReviewRebateRuleWithDB(db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 1, MaxStars: 2, MinContentScore: 1, MaxContentScore: 3,
		Amount: 0, Action: entity.ReviewRebateRuleActionReject,
	})
	if !errors.Is(err, ErrReviewRebateInvalidInput) {
		t.Fatalf("err = %v, want ErrReviewRebateInvalidInput when reject has no reason", err)
	}

	rule, err := CreateReviewRebateRuleWithDB(db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 1, MaxStars: 2, MinContentScore: 1, MaxContentScore: 3,
		Amount: 0, Action: entity.ReviewRebateRuleActionReject, RejectReason: "截图与评价内容不一致",
	})
	if err != nil {
		t.Fatalf("create reject rule with reason: %v", err)
	}
	if rule.RejectReason != "截图与评价内容不一致" {
		t.Fatalf("rejectReason = %q, want the trimmed reason", rule.RejectReason)
	}
}

func TestReviewRebateRuleActionUpdateSwitchesDecisionOwner(t *testing.T) {
	db := newReviewRebateTestDB(t)
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	rule, err := CreateReviewRebateRuleWithDB(db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 5, MaxStars: 5, MinContentScore: 8, MaxContentScore: 10, Amount: 0.8,
	})
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}

	approve := entity.ReviewRebateRuleActionApprove
	updated, err := UpdateReviewRebateRuleWithDB(db, rule.ID, ReviewRebateRuleUpdate{Action: &approve})
	if err != nil {
		t.Fatalf("update action: %v", err)
	}
	if updated.Action != entity.ReviewRebateRuleActionApprove {
		t.Fatalf("action = %q, want approve", updated.Action)
	}

	// 改成驳回却不给理由 → 必须拒绝，且规则保持 approve 不变。
	reject := entity.ReviewRebateRuleActionReject
	if _, err := UpdateReviewRebateRuleWithDB(db, rule.ID, ReviewRebateRuleUpdate{Action: &reject}); !errors.Is(err, ErrReviewRebateInvalidInput) {
		t.Fatalf("err = %v, want ErrReviewRebateInvalidInput when switching to reject without a reason", err)
	}
	rules, err := ListReviewRebateRulesWithDB(db, program.ID)
	if err != nil {
		t.Fatalf("list rules: %v", err)
	}
	if rules[0].Action != entity.ReviewRebateRuleActionApprove {
		t.Fatalf("action after rejected update = %q, want approve unchanged", rules[0].Action)
	}
}
