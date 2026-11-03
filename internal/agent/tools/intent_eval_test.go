package tools

// Offline comparison of models on the pre-turn labeling calls (the
// llm.intent_model_id setting): knowledge lookup for the document assistant
// and for chat agents, and the highlighted-passage intent. Not part of the
// normal test run:
//
//	SSRF_WHITELIST=10.10.0.0/24 WEKNORA_INTENT_EVAL=<items.jsonl> \
//	  [WEKNORA_INTENT_EVAL_MODELS=qwen,gemma] [WEKNORA_INTENT_EVAL_OUT=<out.jsonl>] \
//	  go test -run TestIntentModelEval -count=1 -v ./internal/agent/tools/
//
// items.jsonl lines: {"id","task","text","attachments","selection","label"}
// with task lookup_doc | lookup_chat | selection, label "true"/"false" or a
// selection intent. Every call goes through the production classifiers.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/docformat"
	"github.com/Tencent/WeKnora/internal/models/chat"
	"github.com/Tencent/WeKnora/internal/models/provider"
	"github.com/Tencent/WeKnora/internal/types"
)

type intentEvalItem struct {
	ID          string   `json:"id"`
	Task        string   `json:"task"`
	Text        string   `json:"text"`
	Attachments []string `json:"attachments"`
	Selection   string   `json:"selection"`
	Label       string   `json:"label"`
}

type intentEvalModel struct{ name, baseURL, model string }

func intentEvalModels() []intentEvalModel {
	all := map[string]intentEvalModel{
		"qwen":  {"qwen", "http://10.10.0.240:8000/v1", "Qwen/Qwen3.6-35B-A3B-FP8"},
		"gemma": {"gemma", "http://10.10.0.240:8001/v1", "gemma-4-e4b-it"},
	}
	names := os.Getenv("WEKNORA_INTENT_EVAL_MODELS")
	if names == "" {
		names = "qwen,gemma"
	}
	var out []intentEvalModel
	for _, n := range strings.Split(names, ",") {
		if m, ok := all[strings.TrimSpace(n)]; ok {
			out = append(out, m)
		}
	}
	return out
}

func runIntentItem(ctx context.Context, c docformat.Completer, it intentEvalItem) string {
	switch it.Task {
	case "lookup_doc":
		return strconv.FormatBool(ClassifyKnowledgeLookup(ctx, c, it.Text, it.Attachments...))
	case "lookup_chat":
		return strconv.FormatBool(ClassifyChatKnowledgeLookup(ctx, c, it.Text))
	case "selection":
		return ClassifySelectionIntent(ctx, c, it.Text, it.Selection)
	}
	return "?"
}

func TestIntentModelEval(t *testing.T) {
	path := os.Getenv("WEKNORA_INTENT_EVAL")
	if path == "" {
		t.Skip("set WEKNORA_INTENT_EVAL")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var items []intentEvalItem
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<22)
	for sc.Scan() {
		var it intentEvalItem
		if err := json.Unmarshal(sc.Bytes(), &it); err != nil {
			t.Fatal(err)
		}
		items = append(items, it)
	}
	f.Close()

	preds := map[string]map[string]string{}
	for _, m := range intentEvalModels() {
		model, err := chat.NewChat(&chat.ChatConfig{
			Source: types.ModelSourceRemote, ModelName: m.model, BaseURL: m.baseURL, APIKey: "none",
			Provider: string(provider.ProviderGeneric),
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		c := docformat.ChatCompleter(model)
		pred := map[string]string{}
		var lat []time.Duration
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 4)
		for _, it := range items {
			wg.Add(1)
			sem <- struct{}{}
			go func(it intentEvalItem) {
				defer wg.Done()
				defer func() { <-sem }()
				start := time.Now()
				p := runIntentItem(context.Background(), c, it)
				mu.Lock()
				pred[it.ID] = p
				lat = append(lat, time.Since(start))
				mu.Unlock()
			}(it)
		}
		wg.Wait()
		preds[m.name] = pred
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		var b strings.Builder
		fmt.Fprintf(&b, "== %s  latency p50 %v p95 %v (4 parallel)\n", m.name,
			lat[len(lat)/2].Round(time.Millisecond), lat[len(lat)*95/100].Round(time.Millisecond))
		for _, task := range []string{"lookup_doc", "lookup_chat", "selection"} {
			n, ok, missed, extra := 0, 0, 0, 0
			for _, it := range items {
				if it.Task != task {
					continue
				}
				n++
				p := pred[it.ID]
				if p == it.Label {
					ok++
				} else if task != "selection" && it.Label == "true" {
					missed++ // the dangerous one: a fact question answered from memory
				} else if task != "selection" {
					extra++
				}
			}
			if n == 0 {
				continue
			}
			if task == "selection" {
				fmt.Fprintf(&b, "   %-11s %3d/%3d correct\n", task, ok, n)
			} else {
				fmt.Fprintf(&b, "   %-11s %3d/%3d correct  missed lookups %d  needless lookups %d\n", task, ok, n, missed, extra)
			}
		}
		t.Log("\n" + b.String())
	}
	if out := os.Getenv("WEKNORA_INTENT_EVAL_OUT"); out != "" {
		w, err := os.Create(out)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			row := map[string]any{"id": it.ID, "task": it.Task, "text": it.Text, "gold": it.Label}
			for name, p := range preds {
				row[name] = p[it.ID]
			}
			b, _ := json.Marshal(row)
			w.Write(append(b, '\n'))
		}
		w.Close()
	}
}
