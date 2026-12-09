package vertex

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetRequestURLWithAPIKey(t *testing.T) {
	tests := []struct {
		name      string
		projectID string
		region    string
		stream    bool
		want      string
	}{
		{
			name:      "project ID keeps the global region",
			projectID: "my-project",
			region:    `{"default":"global"}`,
			want:      "https://aiplatform.googleapis.com/v1/projects/my-project/locations/global/publishers/google/models/gemini-4-argon:generateContent?key=test-key",
		},
		{
			name:      "project ID keeps a regional endpoint when streaming",
			projectID: "my-project",
			region:    `{"default":"us-central1"}`,
			stream:    true,
			want:      "https://us-central1-aiplatform.googleapis.com/v1/projects/my-project/locations/us-central1/publishers/google/models/gemini-4-argon:streamGenerateContent?alt=sse&key=test-key",
		},
		{
			name:   "no project ID keeps the express-mode URL",
			region: `{"default":"global"}`,
			want:   "https://aiplatform.googleapis.com/v1/publishers/google/models/gemini-4-argon:generateContent?key=test-key",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				IsStream:        tt.stream,
				OriginModelName: "gemini-4-argon",
				ChannelMeta: &relaycommon.ChannelMeta{
					ApiVersion:        tt.region,
					ApiKey:            "test-key",
					UpstreamModelName: "gemini-4-argon",
					ChannelOtherSettings: dto.ChannelOtherSettings{
						VertexKeyType:   dto.VertexKeyTypeAPIKey,
						VertexProjectID: tt.projectID,
					},
				},
			}
			adaptor := &Adaptor{}
			adaptor.Init(info)

			got, err := adaptor.GetRequestURL(info)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestConvertClaudeRequestDispatchesByRequestMode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const claudeBody = `{
		"model": "placeholder",
		"max_tokens": 512,
		"messages": [
			{"role": "user", "content": "check weather"},
			{"role": "assistant", "content": [{"type": "tool_use", "id": "toolu_1", "name": "get_weather", "input": {"city": "Tokyo"}}]},
			{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "toolu_1", "content": "{\"temp\":22}"}]}
		],
		"tools": [
			{
				"type": "custom",
				"name": "get_weather",
				"description": "Get weather",
				"input_schema": {"type": "object", "properties": {"city": {"type": "string"}}, "required": ["city"]}
			}
		]
	}`

	newClaudeReq := func(t *testing.T, model string) *dto.ClaudeRequest {
		t.Helper()
		var req dto.ClaudeRequest
		require.NoError(t, common.Unmarshal([]byte(claudeBody), &req))
		req.Model = model
		return &req
	}

	t.Run("gemini mode converts to Gemini generateContent and preserves custom tools", func(t *testing.T) {
		previous := model_setting.GetGeminiSettings().RemoveFunctionResponseIdEnabled
		model_setting.GetGeminiSettings().RemoveFunctionResponseIdEnabled = true
		t.Cleanup(func() {
			model_setting.GetGeminiSettings().RemoveFunctionResponseIdEnabled = previous
		})

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{
			OriginModelName: "gemini-2.5-pro",
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeVertexAi,
				UpstreamModelName: "gemini-2.5-pro",
			},
		}
		adaptor := &Adaptor{}
		adaptor.Init(info)

		got, err := adaptor.ConvertClaudeRequest(c, info, newClaudeReq(t, "gemini-2.5-pro"))
		require.NoError(t, err)
		geminiReq, ok := got.(*dto.GeminiChatRequest)
		require.True(t, ok)
		assert.Equal(t, "gemini-2.5-pro", c.GetString("request_model"))

		var groups []struct {
			FunctionDeclarations []map[string]any `json:"functionDeclarations"`
		}
		require.NoError(t, common.Unmarshal(geminiReq.Tools, &groups))
		require.Len(t, groups, 1)
		require.Len(t, groups[0].FunctionDeclarations, 1)
		assert.Equal(t, "get_weather", groups[0].FunctionDeclarations[0]["name"])

		// Vertex AI strips functionCall.id and functionResponse.id when configured.
		require.Len(t, geminiReq.Contents, 3)
		require.NotNil(t, geminiReq.Contents[1].Parts[0].FunctionCall)
		assert.Empty(t, geminiReq.Contents[1].Parts[0].FunctionCall.ID)
		require.NotNil(t, geminiReq.Contents[2].Parts[0].FunctionResponse)
		assert.Empty(t, geminiReq.Contents[2].Parts[0].FunctionResponse.ID)
	})

	t.Run("open source maas mode converts to OpenAI chat completions", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{
			IsStream:        true,
			OriginModelName: "meta/llama-3.1-405b-instruct-maas",
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:          constant.ChannelTypeVertexAi,
				UpstreamModelName:    "meta/llama-3.1-405b-instruct-maas",
				SupportStreamOptions: true,
			},
		}
		adaptor := &Adaptor{}
		adaptor.Init(info)

		got, err := adaptor.ConvertClaudeRequest(c, info, newClaudeReq(t, "meta/llama-3.1-405b-instruct-maas"))
		require.NoError(t, err)
		chatReq, ok := got.(*dto.GeneralOpenAIRequest)
		require.True(t, ok)
		assert.Equal(t, "meta/llama-3.1-405b-instruct-maas", c.GetString("request_model"))
		require.Len(t, chatReq.Tools, 1)
		assert.Equal(t, "get_weather", chatReq.Tools[0].Function.Name)
		require.NotNil(t, chatReq.StreamOptions)
		assert.True(t, chatReq.StreamOptions.IncludeUsage)
	})

	t.Run("claude mode keeps VertexAIClaudeRequest", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{
			OriginModelName: "claude-sonnet-4-5-20250929",
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeVertexAi,
				UpstreamModelName: "claude-sonnet-4-5-20250929",
			},
		}
		adaptor := &Adaptor{}
		adaptor.Init(info)

		got, err := adaptor.ConvertClaudeRequest(c, info, newClaudeReq(t, "claude-sonnet-4-5-20250929"))
		require.NoError(t, err)
		vertexClaudeReq, ok := got.(*VertexAIClaudeRequest)
		require.True(t, ok)
		assert.Equal(t, anthropicVersion, vertexClaudeReq.AnthropicVersion)
		assert.Equal(t, "claude-sonnet-4-5@20250929", c.GetString("request_model"))
		var tools []map[string]json.RawMessage
		rawTools, err := common.Marshal(vertexClaudeReq.Tools)
		require.NoError(t, err)
		require.NoError(t, common.Unmarshal(rawTools, &tools))
		require.Len(t, tools, 1)
	})
}
