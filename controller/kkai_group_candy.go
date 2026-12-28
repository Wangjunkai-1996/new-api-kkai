package controller

import (
	"bytes"
	"context"
	_ "embed"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

//go:embed codex_probe_instructions.txt
var candyProbeInstructions string

const candyPrompt = `在一个黑色的袋子里放有三种口味的糖果，每种糖果有两种不同的形状（圆形和五角星形，不同的形状靠手感可以分辨）。现已知不同口味的糖和不同形状的数量统计如下表。参赛者需要在活动前决定摸出的糖果数目，那么，最少取出多少个糖果才能保证手中同时拥有不同形状的苹果味和桃子味的糖？（同时手中有圆形苹果味匹配五角星桃子味糖果，或者有圆形桃子味匹配五角星苹果味糖果都满足要求）
形状 | 苹果味 | 桃子味 | 西瓜味
圆形 | 7 | 9 | 8
五角星形 | 7 | 6 | 4
不许联网，自己计算。只回答最少取出的糖果总数，使用一个整数，不要解释。`

type groupCandyHandler struct{}

func GetGroupCandyCatalog(c *gin.Context) {
	catalog, err := model.GroupCandyCatalog(c.Request.Context())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, catalog)
}

func (groupCandyHandler) Type() string { return model.SystemTaskTypeGroupCandy }
func (groupCandyHandler) Enabled() bool {
	return len(model.GroupCandyModels()) > 0 || model.QualityDetectionActive()
}
func (groupCandyHandler) Interval() time.Duration { return service.CandyInterval }
func (groupCandyHandler) NewPayload() any         { return nil }

func (groupCandyHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	targets := model.GroupCandyModels()
	archive := model.QualityReady()
	if archive {
		var err error
		targets, err = model.QualityDetectionTargets(ctx)
		if err != nil {
			finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, nil, err)
			return
		}
	}
	userID, err := resolveChannelTestUserID(nil)
	if err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, nil, err)
		return
	}

	results := make(map[string]service.CandySample, len(targets))
	var mu sync.Mutex
	var writeErr error
	var workers sync.WaitGroup
	slots := make(chan struct{}, 8)
	for group, name := range targets {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		workers.Go(func() {
			defer func() { <-slots }()
			if ctx.Err() != nil || !archive && model.GroupCandyModels()[group] != name {
				return
			}
			sample, err := runCandyProbe(ctx, task, runnerID, userID, group, name, archive)
			mu.Lock()
			if err != nil {
				if writeErr == nil {
					writeErr = err
				}
			} else {
				results[group] = sample
			}
			mu.Unlock()
		})
	}
	workers.Wait()
	if ctx.Err() != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, nil, ctx.Err())
		return
	}
	if writeErr != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, results, writeErr)
		return
	}
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, results, nil)
}

func runCandyProbe(ctx context.Context, task *model.SystemTask, runner string, userID int, group, name string, archive bool) (service.CandySample, error) {
	var probe *model.QualityProbe
	if archive {
		var err error
		probe, err = model.BeginQualityProbe(ctx, task, runner, group, name)
		if err != nil {
			return service.CandySample{}, err
		}
		if probe.State == "completed" {
			return service.CandySample{Model: probe.Model, Status: probe.Status, Answer: probe.Answer, ProbeID: probe.ProbeID, CheckedAt: probe.CheckedAtMS / 1000}, nil
		}
	}
	sample := checkGroupCandy(ctx, userID, group, name)
	checked := time.Now().UnixMilli()
	sample.Model, sample.CheckedAt = name, checked/1000
	if probe != nil {
		probe.CheckedAtMS, probe.Status, probe.Answer, probe.ArchiveAnswer = checked, sample.Status, sample.Answer, sample.ArchiveAnswer
		sample.ProbeID = probe.ProbeID
		if err := model.FinishQualityProbe(ctx, *probe); err != nil {
			return service.CandySample{}, err
		}
	}
	return sample, nil
}

func checkGroupCandy(ctx context.Context, userID int, group, name string) service.CandySample {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	channel, err := model.GetRandomSatisfiedChannel(group, name, 0, []dto.ChannelFilter{
		{Kind: dto.FilterRequestPath, RequestPath: "/v1/responses"},
		{Kind: dto.FilterTaskPluginIdentity, RequestPath: "/v1/responses"},
	})
	if err != nil || channel == nil {
		return service.CandySample{Status: service.CandyFailed}
	}
	result := runChannelDiagnostic(ctx, channel, userID, name, string(relaytypes.EndpointTypeOpenAIResponse), true, group)
	if result.candy.Status == "" || ctx.Err() != nil {
		return service.CandySample{Status: service.CandyFailed}
	}
	return result.candy
}

func newGroupCandyRequest(channel *model.Channel, name string) (*relaydto.OpenAIResponsesRequest, error) {
	input, err := common.Marshal([]map[string]any{{
		"role":    "user",
		"content": []map[string]string{{"type": "input_text", "text": candyPrompt}},
	}})
	if err != nil {
		return nil, err
	}
	req := &relaydto.OpenAIResponsesRequest{Model: name, Input: input, Stream: common.GetPointer(true)}
	base := strings.TrimSpace(channel.GetBaseURL())
	if base == "" {
		base = constant.GetChannelBaseURL(channel.Type)
	}
	endpoint, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	// Match Sub2's direct Platform API probe. The Codex adaptor sets store=false for OAuth.
	if channel.Type != constant.ChannelTypeCodex && strings.EqualFold(strings.TrimSuffix(endpoint.Hostname(), "."), "api.openai.com") {
		return req, nil
	}
	req.Instructions, err = common.Marshal(candyProbeInstructions)
	return req, err
}

// Only grade the assistant's completed output. A partial stream can contain
// plausible answers in reasoning, deltas or error messages.
func gradeCandyResponse(body []byte) service.CandySample {
	body = bytes.TrimSpace(body)
	var response relaydto.OpenAIResponsesResponse
	var deltas strings.Builder
	if bytes.HasPrefix(body, []byte("{")) {
		if common.Unmarshal(body, &response) != nil {
			return service.CandySample{Status: service.CandyFailed}
		}
	} else {
		for line := range bytes.Lines(body) {
			payload, ok := bytes.CutPrefix(line, []byte("data:"))
			payload = bytes.TrimSpace(payload)
			if !ok || bytes.Equal(payload, []byte("[DONE]")) {
				continue
			}
			var event relaydto.ResponsesStreamResponse
			if common.Unmarshal(payload, &event) != nil || event.Error != nil {
				return service.CandySample{Status: service.CandyFailed}
			}
			switch event.Type {
			case "response.output_text.delta":
				if response.Status != nil {
					return service.CandySample{Status: service.CandyFailed}
				}
				deltas.WriteString(event.Delta)
			case "response.completed", "response.done":
				if event.Response == nil || response.Status != nil {
					return service.CandySample{Status: service.CandyFailed}
				}
				response = *event.Response
			case "error", "response.failed", "response.incomplete", "response.refusal.delta", "response.refusal.done":
				return service.CandySample{Status: service.CandyFailed}
			}
		}
	}
	if string(response.Status) != `"completed"` || response.Error != nil || response.IncompleteDetails != nil {
		return service.CandySample{Status: service.CandyFailed}
	}
	var answer strings.Builder
	for _, item := range response.Output {
		if item.Type != "message" || item.Role != "assistant" {
			continue
		}
		if item.Status != "" && item.Status != "completed" {
			return service.CandySample{Status: service.CandyFailed}
		}
		for _, part := range item.Content {
			if part.Type == "refusal" {
				return service.CandySample{Status: service.CandyFailed}
			}
			if part.Type == "output_text" {
				answer.WriteString(part.Text)
			}
		}
	}
	text := answer.String()
	// Some streams omit output on completion. Never substitute partial
	// deltas for an explicit empty or non-assistant final answer.
	if response.Output == nil {
		text = deltas.String()
	}
	// 12 stars guarantee both flavors, 9 circles guarantee at least one.
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return service.CandySample{Status: service.CandyFailed}
	}
	status := service.ClassifyCandyAnswer(trimmed)
	if status == service.CandyFailed {
		return service.CandySample{Status: service.CandyFailed, ArchiveAnswer: text}
	}
	return service.CandySample{Status: status, Answer: text}
}
