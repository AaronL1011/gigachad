package agent

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/modules/agent/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm"
)

// request builds what the model is asked: the system prompt, the conversation
// (as much of it as fits) and the tools the owner may use.
func (r *runner) request(ctx context.Context, th store.AgentThread, who identity.Principal, items []store.AgentItem, calls []store.AgentCall) llm.Request {
	tools := r.tb.For(who, AccessWrite, true)
	req := llm.Request{
		Endpoint:  th.Endpoint,
		System:    r.system(ctx, th, who, len(tools) > 0),
		Messages:  trim(messages(items, calls), r.opts.History),
		MaxTokens: r.opts.MaxTokens,
	}
	if _, ok := r.models.Lookup(req.Endpoint); !ok {
		req.Endpoint = "" // the thread's endpoint was disconnected: use the default
	}
	for _, t := range tools {
		if proposeOnly(th) {
			t = t.Proposed()
		}
		req.Tools = append(req.Tools, t.LLM())
	}
	return req
}

func (r *runner) system(ctx context.Context, th store.AgentThread, who identity.Principal, tools bool) string {
	name := "the user"
	if u, err := r.users().User(ctx, who.Actor); err == nil && u.Label() != "" {
		name = u.Label()
	}
	var b strings.Builder
	b.WriteString("You are the assistant in " + r.app + ", working for " + name + ", whose role in this workspace is " + string(who.Role) + ".\n")
	b.WriteString("Today is " + time.Now().Format("Monday, 2 January 2006") + ".\n\n")
	if tools {
		b.WriteString("You can read and change things only through your tools, which act as " + name + " with their permissions.\n")
		b.WriteString("- Look things up with a tool before acting on them. Never invent IDs.\n")
		b.WriteString("- A tool that needs approval is only proposed when you call it; " + name + " decides. Say briefly what you proposed.\n")
		b.WriteString("- Tools that say \"Shows the user\" display things in the conversation. Prefer them to long lists in text.\n")
		b.WriteString("- If a tool fails, read its error: fix the call and try again, or explain what went wrong.\n")
	} else {
		b.WriteString("You have no tools here, so you can only talk: you can't see or change anything in the app.\n")
	}
	if th.Kind == KindRoutine {
		b.WriteString("\nThis is a routine, \"" + th.Title + "\", which " + name + " set up to run on a schedule. Nobody is watching as you work: " +
			"every change you'd make is proposed, and " + name + " reviews the proposals later. Finish with a short summary of what you found and what you proposed.\n")
	}
	b.WriteString("Keep replies short and plain.")
	if r.opts.Instructions != "" {
		b.WriteString("\n\n" + r.opts.Instructions)
	}
	return b.String()
}

// messages turns the transcript into conversation turns. Every call gets a
// result, even one that never ran, because models require the pairing.
func messages(items []store.AgentItem, calls []store.AgentCall) []llm.Message {
	byItem := map[int64][]store.AgentCall{}
	for _, c := range calls {
		byItem[c.ItemSeq] = append(byItem[c.ItemSeq], c)
	}
	var out []llm.Message
	for _, it := range items {
		switch it.Kind {
		case "ask":
			out = append(out, llm.Message{Role: llm.User, Text: it.Text})
		case "reply":
			m := llm.Message{Role: llm.Assistant, Text: it.Text}
			cs := byItem[it.Seq]
			for _, c := range cs {
				m.Calls = append(m.Calls, llm.Call{ID: c.ID, Name: strings.ReplaceAll(c.Tool, ".", "_"), Args: json.RawMessage(c.Args)})
			}
			out = append(out, m)
			for _, c := range cs {
				res := llm.Message{Role: llm.ToolResult, CallID: c.ID, Text: c.Result, Error: c.State != CallDone}
				switch c.State {
				case CallDone, CallFailed:
				case CallDeclined:
					res.Text = string(declined)
				default:
					res.Text = string(notRun)
				}
				out = append(out, res)
			}
		}
	}
	return out
}

// trim keeps the most recent turns that fit in limit characters, always starting
// at something the person asked (so no result is cut from its call), and always
// keeping the latest ask.
func trim(msgs []llm.Message, limit int) []llm.Message {
	size := func(m llm.Message) int {
		n := len(m.Text)
		for _, c := range m.Calls {
			n += len(c.Args) + len(c.Name)
		}
		return n
	}
	total, start := 0, len(msgs)
	for i := len(msgs) - 1; i >= 0; i-- {
		total += size(msgs[i])
		if msgs[i].Role == llm.User {
			if total > limit && start < len(msgs) {
				break
			}
			start = i
		}
	}
	if start == len(msgs) {
		return msgs
	}
	return msgs[start:]
}
