package upstream

import (
	"net/http"
	"strings"
	"testing"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

// TestApplyModelVisibility 客户端可选集合（agents 并集 ∪ 试用横幅）之外的
// 全量条目只标 Hidden（移植自 jin66god/workbuddy2api-panel 的测试，MIT）。
func TestApplyModelVisibility(t *testing.T) {
	out := map[string]ModelInfo{
		"glm-5.2":        {ID: "glm-5.2"},
		"deepseek-v3-1":  {ID: "deepseek-v3-1"},
		"hy4dev1128-exp": {ID: "hy4dev1128-exp"},
	}
	applyModelVisibility(out, []string{"glm-5.2", " glm-5.2 ", ""})
	if out["glm-5.2"].Hidden {
		t.Error("可见模型不该被标 Hidden")
	}
	if !out["deepseek-v3-1"].Hidden || !out["hy4dev1128-exp"].Hidden {
		t.Error("集合外条目应标 Hidden")
	}
	// 集合为空（上游没下发 agents）时一个都不标，避免整张目录被清空。
	out2 := map[string]ModelInfo{"a": {ID: "a"}}
	applyModelVisibility(out2, nil)
	if out2["a"].Hidden {
		t.Error("无 agents 时不应标记任何条目")
	}
}

// TestFetchV3ModelsSkipsNonVisible /v3/config 全量 data.models 里的实验/内部 hy4
// 变体（agents 并集之外）不得透出到模型列表；agents 里的模型与试用横幅模型保留。
//
// 回归背景：此前不解析 data.agents，整份 data.models 都透出，面板与 /v1/models
// 列出 16 个 CN hy4 条目（含 hy4dev* / hy4*ctrl / hy4-preview-exp 等桌面客户端
// 下拉框里根本没有的模型）——即用户反馈的「hy4 还是那么多」。
func TestFetchV3ModelsSkipsNonVisible(t *testing.T) {
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/v3/config") {
			return jsonResp(200, `{"code":0,"data":{
				"models":[
					{"id":"glm-5.2","maxInputTokens":200000,"maxOutputTokens":64000},
					{"id":"hy4std","maxInputTokens":200000,"maxOutputTokens":64000},
					{"id":"hy4dev1128a-exp1","maxInputTokens":200000,"maxOutputTokens":64000},
					{"id":"hy4ctrl","maxInputTokens":200000,"maxOutputTokens":64000},
					{"id":"hy4-preview-f","maxInputTokens":200000,"maxOutputTokens":64000},
					{"id":"hy4dev1130b-exp4","maxInputTokens":200000,"maxOutputTokens":64000}
				],
				"agents":[{"name":"cli","models":["glm-5.2","hy4std"]}],
				"productFeaturesConfig":{"ModelTrialBanner":{"banners":[{"modelId":"hy4-preview-f","targetModelId":"hy4std"}]}}
			}}`), nil
		}
		return jsonResp(404, `{}`), nil
	})
	infos, err := c.fetchV3Models(&auth.Auth{UID: "u1", AccessToken: "at"})
	if err != nil {
		t.Fatalf("fetchV3Models: %v", err)
	}
	got := map[string]bool{}
	for _, mi := range infos {
		got[mi.ID] = true
	}
	for _, want := range []string{"glm-5.2", "hy4std", "hy4-preview-f"} {
		if !got[want] {
			t.Errorf("%s missing from visible model list: %v", want, got)
		}
	}
	for _, hidden := range []string{"hy4dev1128a-exp1", "hy4ctrl", "hy4dev1130b-exp4"} {
		if got[hidden] {
			t.Errorf("%s (outside agents union) must not be listed: %v", hidden, got)
		}
	}
	if len(got) != 3 {
		t.Errorf("want 3 visible models, got %d: %v", len(got), got)
	}
}
