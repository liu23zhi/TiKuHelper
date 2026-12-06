package controller

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/service"
)

// Inspect wiring without invoking the handler or supplying any session.
func TestScriptHeartbeatUsesOnlyTheFixedControlAndOrdinaryResponses(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "script.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var responses []string
	for _, declaration := range file.Decls {
		fn, ok := declaration.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "HeartbeatScriptRunSession" {
			continue
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			method, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || method.Sel.Name != "JSON" {
				return true
			}
			switch body := call.Args[1].(type) {
			case *ast.Ident:
				responses = append(responses, body.Name)
			case *ast.CallExpr:
				constructor, ok := body.Fun.(*ast.Ident)
				if !ok {
					t.Fatal("heartbeat control must use its fixed local constructor")
				}
				responses = append(responses, constructor.Name)
			default:
				responses = append(responses, "untyped response")
			}
			return true
		})
	}
	want := []string{"newScriptHeartbeatControlEnvelope", "state"}
	if !slices.Equal(responses, want) {
		t.Fatalf("heartbeat responses = %v, want %v", responses, want)
	}
}

// Exercise JSON serialization alone: no handler, request, DB or client action.
func TestScriptHeartbeatJSONHasOnlyTheExistingTypedFields(t *testing.T) {
	expires := time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		response any
		wantJSON map[string]any
	}{
		{
			name:     "fixed control",
			response: newScriptHeartbeatControlEnvelope(expires),
			wantJSON: map[string]any{
				"expiresAt":     "2030-01-02T03:04:05Z",
				"destroy":       true,
				"destroyReason": service.ScriptRemoteDestructReasonLiteral,
				"message":       service.ScriptRemoteDestructMessage,
			},
		},
		{
			name:     "ordinary heartbeat",
			response: service.ScriptHeartbeatState{ExpiresAt: expires},
			wantJSON: map[string]any{"expiresAt": "2030-01-02T03:04:05Z", "destroy": false},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encoded, err := json.Marshal(tc.response)
			if err != nil {
				t.Fatal(err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(encoded, &decoded); err != nil {
				t.Fatal(err)
			}
			// An exact comparison rejects additional keys of any kind, and
			// checks JSON types (a string is not a boolean).
			if !reflect.DeepEqual(decoded, tc.wantJSON) {
				t.Fatalf("unexpected heartbeat envelope: %s", encoded)
			}
			if tc.name == "fixed control" {
				legacy, err := json.Marshal(tc.wantJSON)
				if err != nil || string(encoded) != string(legacy) {
					t.Fatalf("typed control changed the former map encoding: %q vs %q, err=%v", encoded, legacy, err)
				}
			}
		})
	}
}
