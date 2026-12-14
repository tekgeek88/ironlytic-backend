package planner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

// Planning sends the request, constraints and shared choices. Opted-in
// planning can also include goal, experience and preferred public lifts.
// History questions use separate, question-only input.
type model struct {
	key, name string
	client    *http.Client
}

func newModel(key, name string) model {
	return model{key: key, name: name, client: &http.Client{Timeout: 25 * time.Second}}
}

func (m model) generate(ctx context.Context, instruction string, input, destination any) error {
	return m.generateWithLimit(ctx, instruction, input, destination, 1200)
}

func (m model) generateWithLimit(ctx context.Context, instruction string, input, destination any, maxCompletionTokens int) error {
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{
		"model": m.name, "store": false, "max_completion_tokens": maxCompletionTokens,
		"response_format": map[string]string{"type": "json_object"},
		"messages":        []map[string]string{{"role": "system", "content": instruction}, {"role": "user", "content": string(data)}},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.openai.com/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.key)
	req.Header.Set("Content-Type", "application/json")
	res, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var reply struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct{ Content string }
		}
	}
	if res.StatusCode != http.StatusOK {
		return errors.New("model request unsuccessful")
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(&reply); err != nil {
		return err
	}
	if len(reply.Choices) != 1 || reply.Choices[0].FinishReason != "stop" {
		return errors.New("incomplete model response")
	}
	return json.Unmarshal([]byte(reply.Choices[0].Message.Content), destination)
}
