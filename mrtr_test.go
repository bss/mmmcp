package mmmcp_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/mmmcp"
	"github.com/obot-platform/mmmcp/config"
	"github.com/obot-platform/mmmcp/testserver"
	"github.com/obot-platform/mmmcp/toolsearch"
)

func TestCompositePreservesModernMultiRoundTripFields(t *testing.T) {
	const toolName, question, state = "interactive", "approval", "state-1"
	fixture := testserver.New(t, testserver.Options{Tools: []testserver.Tool{{
		Definition: &mcp.Tool{Name: toolName, InputSchema: map[string]any{"type": "object"}},
		Handler: func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if caps := req.ClientCapabilities(); caps == nil || caps.Elicitation == nil || caps.Elicitation.Form == nil {
				return &mcp.CallToolResult{}, nil
			}
			if req.Params.RequestState == state {
				answer, ok := req.Params.InputResponses[question].(*mcp.ElicitResult)
				if !ok {
					return nil, errors.New("retry omitted elicitation response")
				}
				return &mcp.CallToolResult{StructuredContent: answer}, nil
			}
			return &mcp.CallToolResult{
				InputRequests: mcp.InputRequestMap{question: &mcp.ElicitParams{Mode: "form", Message: "continue?"}},
				RequestState:  state,
			}, nil
		},
	}}})
	composite, err := mmmcp.New(t.Context(), &config.Config{ToolSearch: true, Servers: []config.Server{{Name: "fixture", URL: fixture.URL}}}, mmmcp.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer composite.Close()
	frontend := httptest.NewServer(composite.HTTPHandler())
	defer frontend.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "mrtr-test", Version: "test"}, &mcp.ClientOptions{MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true}})
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: frontend.URL, HTTPClient: frontend.Client(), DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	search, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: toolsearch.SearchToolName, Arguments: map[string]any{"query": toolName}})
	if err != nil {
		t.Fatal(err)
	}
	found := decodeSearchResults(t, search).Tools
	if len(found) != 1 {
		t.Fatalf("found %d tools, want one", len(found))
	}
	args := map[string]any{"name": found[0].Reference.Name, "revision": found[0].Revision}

	for _, tc := range []struct {
		name        string
		elicitation *mcp.ElicitationCapabilities
		answer      string
	}{
		{name: "explicit form", elicitation: &mcp.ElicitationCapabilities{Form: &mcp.FormElicitationCapabilities{}}, answer: "accept"},
		{name: "absent"},
		{name: "implicit form", elicitation: &mcp.ElicitationCapabilities{}, answer: "decline"},
		{name: "URL only", elicitation: &mcp.ElicitationCapabilities{URL: &mcp.URLElicitationCapabilities{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := &mcp.CallToolParams{Name: toolsearch.CallToolName, Arguments: args, Meta: mcp.Meta{
				mcp.MetaKeyClientCapabilities: &mcp.ClientCapabilities{Elicitation: tc.elicitation},
			}}
			first, err := session.CallTool(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			if tc.answer == "" {
				if first.NeedsInput() || first.IsError || len(first.Content) != 0 {
					t.Fatalf("caller without form support got %+v", first)
				}
				return
			}
			if !first.NeedsInput() || first.RequestState != state || first.InputRequests[question] == nil {
				t.Fatalf("input-required result = %+v", first)
			}
			params.RequestState = first.RequestState
			answer := &mcp.ElicitResult{Action: tc.answer}
			want := map[string]any{"action": tc.answer}
			if tc.answer == "accept" {
				answer.Content = map[string]any{"choice": "once"}
				want["content"] = answer.Content
			}
			params.InputResponses = mcp.InputResponseMap{question: answer}
			result, err := session.CallTool(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			assertToolOutput(t, result, want)
		})
	}
}
