package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// TestConvertImageEditRequestMultipart verifies that ConvertImageRequest
// re-serializes multipart image edit requests with all fields (including
// stream) and the file intact, both when the form was already parsed and when
// it must be re-parsed from the reusable body.
func TestConvertImageEditRequestMultipart(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newMultipartContext := func(t *testing.T, prompt string) *gin.Context {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		require.NoError(t, writer.WriteField("model", "gpt-image-1"))
		require.NoError(t, writer.WriteField("prompt", prompt))
		require.NoError(t, writer.WriteField("stream", "true"))
		require.NoError(t, writer.WriteField("partial_images", "3"))
		part, err := writer.CreateFormFile("image", "input.png")
		require.NoError(t, err)
		_, err = part.Write([]byte("fake image"))
		require.NoError(t, err)
		require.NoError(t, writer.WriteField("complexity", "low"))
		for _, name := range []string{"mask", "markup"} {
			part, err := writer.CreateFormFile(name, name+".png")
			require.NoError(t, err)
			_, err = part.Write([]byte("fake " + name))
			require.NoError(t, err)
		}
		require.NoError(t, writer.Close())

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", &body)
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		return c
	}

	convertAndReplay := func(t *testing.T, c *gin.Context, prompt string) {
		info := &relaycommon.RelayInfo{
			RelayMode: relayconstant.RelayModeImagesEdits,
		}
		request := dto.ImageRequest{
			Model:  "gpt-image-1",
			Prompt: prompt,
			Stream: common.GetPointer(true),
		}

		converted, err := (&Adaptor{}).ConvertImageRequest(c, info, request)
		require.NoError(t, err)
		convertedBody, ok := converted.(*bytes.Buffer)
		require.True(t, ok)

		replayedRequest := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(convertedBody.Bytes()))
		replayedRequest.Header.Set("Content-Type", c.Request.Header.Get("Content-Type"))
		require.NoError(t, replayedRequest.ParseMultipartForm(32<<20))

		require.Equal(t, "gpt-image-1", replayedRequest.PostForm.Get("model"))
		require.Equal(t, prompt, replayedRequest.PostForm.Get("prompt"))
		require.Equal(t, "true", replayedRequest.PostForm.Get("stream"))
		require.Equal(t, "3", replayedRequest.PostForm.Get("partial_images"))
		require.Len(t, replayedRequest.MultipartForm.File["image"], 1)
		require.Equal(t, "low", replayedRequest.PostForm.Get("complexity"))
		require.Len(t, replayedRequest.MultipartForm.File["mask"], 1)
		require.Len(t, replayedRequest.MultipartForm.File["markup"], 1)

		file, err := replayedRequest.MultipartForm.File["image"][0].Open()
		require.NoError(t, err)
		defer file.Close()
		fileBytes, err := io.ReadAll(file)
		require.NoError(t, err)
		require.Equal(t, []byte("fake image"), fileBytes)
	}

	t.Run("with pre-parsed form", func(t *testing.T) {
		prompt := "edit this image"
		c := newMultipartContext(t, prompt)
		require.NoError(t, c.Request.ParseMultipartForm(32<<20))

		convertAndReplay(t, c, prompt)
	})

	t.Run("re-parses reusable body when form is missing", func(t *testing.T) {
		prompt := "edit without pre-parsed form"
		c := newMultipartContext(t, prompt)

		storage, err := common.GetBodyStorage(c)
		require.NoError(t, err)
		c.Request.Body = io.NopCloser(storage)
		c.Request.MultipartForm = nil
		c.Request.PostForm = nil

		convertAndReplay(t, c, prompt)
	})
}

// stubXinMengMedia records reference and result uploads and serves result
// downloads without the Worker or the network.
func stubXinMengMedia(t *testing.T, results map[string][]byte) *[][]byte {
	t.Helper()
	var uploads [][]byte
	previousReference, previousUpload, previousDownload := uploadXinMengReferenceImage, uploadImageResult, downloadImageResult
	upload := func(_ context.Context, image io.ReadSeeker) (string, error) {
		content, err := io.ReadAll(image)
		require.NoError(t, err)
		uploads = append(uploads, content)
		return fmt.Sprintf("https://assets.example/media/reference-media/%d.png", len(uploads)), nil
	}
	uploadXinMengReferenceImage, uploadImageResult = upload, upload
	downloadImageResult = func(ctx context.Context, sourceURL string) ([]byte, error) {
		if strings.HasPrefix(sourceURL, "data:") {
			return fetchImageResult(ctx, sourceURL)
		}
		content, ok := results[sourceURL]
		require.True(t, ok, "unexpected download %s", sourceURL)
		return content, nil
	}
	t.Cleanup(func() {
		uploadXinMengReferenceImage, uploadImageResult, downloadImageResult = previousReference, previousUpload, previousDownload
	})
	return &uploads
}

func newXinMengJSONContext(path string) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	return c
}

func xinMengInfo(mode int, model string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		RelayMode:   mode,
		RelayFormat: types.RelayFormatOpenAIImage,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: model},
	}
}

// XinMeng (Midjourney / Seedream behind an OpenAI-type channel) rejects GPT
// Image fields with "property ... should not exist", has no /images/edits and
// reads reference images only by URL.
func TestXinMengImageRequestsDropGPTOnlyFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubXinMengMedia(t, nil)
	for _, mode := range []int{relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits} {
		request := dto.ImageRequest{
			Model:          "midjourney-v8.2",
			Prompt:         "a cat",
			N:              common.GetPointer(uint(2)),
			Size:           "1024x1024",
			Quality:        "standard",
			ResponseFormat: "url",
			Style:          json.RawMessage(`"vivid"`),
			Background:     json.RawMessage(`"transparent"`),
			Moderation:     json.RawMessage(`"low"`),
			OutputFormat:   json.RawMessage(`"png"`),
			PartialImages:  json.RawMessage(`2`),
			Stream:         common.GetPointer(true),
			Image:          json.RawMessage(`"https://88api.ai/cat.png"`),
		}

		converted, err := (&Adaptor{}).ConvertImageRequest(newXinMengJSONContext("/v1/images/generations"), xinMengInfo(mode, "midjourney-v8.2"), request)
		require.NoError(t, err)
		body, err := common.Marshal(converted)
		require.NoError(t, err)
		assert.JSONEq(t, `{
			"model":"midjourney-v8.2",
			"prompt":"a cat",
			"n":2,
			"size":"1024x1024",
			"quality":"standard",
			"response_format":"url",
			"image":"https://88api.ai/cat.png"
		}`, string(body), "relay mode %d", mode)
	}
}

func TestXinMengImageInputsBecomePublicURLs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	png := []byte("\x89PNG\r\n\x1a\nfake image")
	encoded := base64.StdEncoding.EncodeToString(png)

	for _, tc := range []struct {
		name, model, image, want string
		uploads                  int
	}{
		{"data URL", "midjourney-v8.2", `"data:image/png;base64,` + encoded + `"`, `"https://assets.example/media/reference-media/1.png"`, 1},
		{"bare base64", "midjourney-v8.2-fast", `"` + encoded + `"`, `"https://assets.example/media/reference-media/1.png"`, 1},
		{"URL kept", "midjourney-v8.2", `"https://88api.ai/cat.png"`, `"https://88api.ai/cat.png"`, 0},
		{"single-item array", "midjourney-v8.2-turbo", `["data:image/png;base64,` + encoded + `"]`, `"https://assets.example/media/reference-media/1.png"`, 1},
		{"other models untouched", "gpt-image-1", `"data:image/png;base64,` + encoded + `"`, `"data:image/png;base64,` + encoded + `"`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uploads := stubXinMengMedia(t, nil)
			request := dto.ImageRequest{Model: tc.model, Prompt: "edit", Image: json.RawMessage(tc.image)}

			converted, err := (&Adaptor{}).ConvertImageRequest(newXinMengJSONContext("/v1/images/edits"), xinMengInfo(relayconstant.RelayModeImagesEdits, tc.model), request)
			require.NoError(t, err)
			body, err := common.Marshal(converted)
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, gjson.GetBytes(body, "image").Raw)
			require.Len(t, *uploads, tc.uploads)
			for _, upload := range *uploads {
				assert.Equal(t, png, upload)
			}
		})
	}

	t.Run("invalid image is a client error", func(t *testing.T) {
		uploads := stubXinMengMedia(t, nil)
		request := dto.ImageRequest{Model: "midjourney-v8.2", Prompt: "edit", Image: json.RawMessage(`"not an image!"`)}
		_, err := (&Adaptor{}).ConvertImageRequest(newXinMengJSONContext("/v1/images/edits"), xinMengInfo(relayconstant.RelayModeImagesEdits, "midjourney-v8.2"), request)
		var apiErr *types.NewAPIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		assert.Empty(t, *uploads)
	})
}

func TestXinMengMultipartImageEditBecomesJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	uploads := stubXinMengMedia(t, nil)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "midjourney-v8.2"))
	require.NoError(t, writer.WriteField("prompt", "edit"))
	require.NoError(t, writer.WriteField("n", "1"))
	require.NoError(t, writer.WriteField("response_format", "url"))
	require.NoError(t, writer.WriteField("stream", "true"))
	require.NoError(t, writer.WriteField("output_format", "png"))
	for _, name := range []string{"first.png", "second.png"} {
		part, err := writer.CreateFormFile("image[]", name)
		require.NoError(t, err)
		_, err = part.Write([]byte(name))
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", &body)
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	info := xinMengInfo(relayconstant.RelayModeImagesEdits, "midjourney-v8.2")
	request := dto.ImageRequest{Model: "midjourney-v8.2", Prompt: "edit", N: common.GetPointer(uint(1)), Stream: common.GetPointer(true)}

	converted, err := (&Adaptor{}).ConvertImageRequest(c, info, request)
	require.NoError(t, err)
	_, isMultipart := converted.(*bytes.Buffer)
	require.False(t, isMultipart)
	encoded, err := common.Marshal(converted)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"model":"midjourney-v8.2",
		"prompt":"edit",
		"n":1,
		"response_format":"url",
		"image_urls":["https://assets.example/media/reference-media/1.png","https://assets.example/media/reference-media/2.png"]
	}`, string(encoded))
	assert.Equal(t, [][]byte{[]byte("first.png"), []byte("second.png")}, *uploads)

	header := http.Header{}
	require.NoError(t, (&Adaptor{}).SetupRequestHeader(c, &header, info))
	assert.Equal(t, "application/json", header.Get("Content-Type"))
}

// XinMeng's image field takes one string, and its documented image_urls and
// aspect_ratio fields are outside our DTO. Every reference image field is
// merged into image (one image) or image_urls (several), aspect_ratio is
// forwarded, and other undeclared fields are still dropped because XinMeng
// rejects unknown properties.
func TestXinMengReferenceImagesAndAspectRatio(t *testing.T) {
	gin.SetMode(gin.TestMode)
	png := []byte("fake png image")
	encoded := base64.StdEncoding.EncodeToString(png)
	for _, tc := range []struct {
		name, body, want string
		uploads          int
	}{
		{
			"image_urls and aspect_ratio",
			`{"model":"midjourney-v8.2","prompt":"p","aspect_ratio":"16:9","image_urls":["https://a.example/1.png","https://a.example/2.png"],"seed_extra":1}`,
			`{"model":"midjourney-v8.2","prompt":"p","aspect_ratio":"16:9","image_urls":["https://a.example/1.png","https://a.example/2.png"]}`, 0,
		},
		{
			"image array becomes image_urls",
			`{"model":"midjourney-v8.2","prompt":"p","image":["https://a.example/1.png","data:image/png;base64,` + encoded + `"]}`,
			`{"model":"midjourney-v8.2","prompt":"p","image_urls":["https://a.example/1.png","https://assets.example/media/reference-media/1.png"]}`, 1,
		},
		{
			"fields merged in order without duplicates",
			`{"model":"midjourney-v8.2-fast","prompt":"p","image":"https://a.example/1.png","images":["https://a.example/2.png"],"referenceImages":["https://a.example/1.png","https://a.example/3.png"]}`,
			`{"model":"midjourney-v8.2-fast","prompt":"p","image_urls":["https://a.example/1.png","https://a.example/2.png","https://a.example/3.png"]}`, 0,
		},
		{
			"single image_urls entry is sent as image",
			`{"model":"midjourney-v8.2","prompt":"p","image_urls":["https://a.example/1.png"],"aspect_ratio":null}`,
			`{"model":"midjourney-v8.2","prompt":"p","image":"https://a.example/1.png"}`, 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uploads := stubXinMengMedia(t, nil)
			var request dto.ImageRequest
			require.NoError(t, common.Unmarshal([]byte(tc.body), &request))
			converted, err := (&Adaptor{}).ConvertImageRequest(newXinMengJSONContext("/v1/images/generations"), xinMengInfo(relayconstant.RelayModeImagesGenerations, request.Model), request)
			require.NoError(t, err)
			body, err := common.Marshal(converted)
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, string(body))
			assert.Len(t, *uploads, tc.uploads)
		})
	}

	for _, body := range []string{
		`{"model":"midjourney-v8.2","prompt":"p","aspect_ratio":16}`,
		`{"model":"midjourney-v8.2","prompt":"p","image_urls":[{"url":"https://a.example/1.png"}]}`,
	} {
		var request dto.ImageRequest
		require.NoError(t, common.Unmarshal([]byte(body), &request))
		_, err := (&Adaptor{}).ConvertImageRequest(newXinMengJSONContext("/v1/images/generations"), xinMengInfo(relayconstant.RelayModeImagesGenerations, request.Model), request)
		var apiErr *types.NewAPIError
		require.ErrorAs(t, err, &apiErr, body)
		assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode, body)
		assert.True(t, types.IsSkipRetryError(apiErr), body)
	}
}

// Requests XinMeng refuses fail the same way on every attempt, and after the
// 504 handoff it keeps running (and charging) the original task, so these
// must not be retried. Transient upstream failures still are.
func TestXinMengImageRejectionIsNotRetried(t *testing.T) {
	mj := xinMengInfo(relayconstant.RelayModeImagesGenerations, "midjourney-v8.2")
	for _, tc := range []struct {
		status  int
		message string
		info    *relaycommon.RelayInfo
		want    bool
	}{
		{http.StatusBadRequest, "提示词过长: 1334 字符", mj, true},
		{http.StatusTooManyRequests, "1 秒内重复提交相同请求, 请稍候再试", mj, true},
		{http.StatusTooManyRequests, "rate limit exceeded", mj, false},
		{http.StatusGatewayTimeout, "上游生成超过 10 分钟仍在排队, 任务已转后台继续执行", mj, true},
		{http.StatusBadGateway, "上游渠道 任务失败: upstream code=9: upstream submit failure: RELAX@1: 无效参数", mj, true},
		{http.StatusBadGateway, "上游渠道 任务失败: upstream code=4: --q 必须是数字,得到 'high'", mj, true},
		{http.StatusBadGateway, "上游渠道 任务失败: Your prompt did not pass content safety review.", mj, true},
		{http.StatusBadGateway, "上游渠道 任务失败: An input file is in a format this model can't process.", mj, true},
		{http.StatusBadGateway, "上游渠道 任务失败: This model couldn't complete your request right now. Please try again", mj, false},
		{http.StatusBadGateway, "无效参数", xinMengInfo(relayconstant.RelayModeImagesGenerations, "gpt-image-2"), false},
	} {
		err := types.NewOpenAIError(errors.New(tc.message), types.ErrorCodeBadResponseStatusCode, tc.status)
		assert.Equal(t, tc.want, IsXinMengImageRejection(tc.info, err), "%d %s", tc.status, tc.message)
	}
}

// Upstream result links name the provider's image host, which is often slow
// or blocked in mainland China and expires quickly. Clients receive the image
// inline by default, or our own copy when they ask for links, while the billed
// count still follows the upstream payloads.
func TestImageResultLinksAreDelivered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	results := map[string][]byte{"https://getapib.org/image/a.png": []byte("first"), "https://getapib.org/image/b.png": []byte("second")}
	twoLinks := `{"created":1792057170,"provider":"xinmeng","data":[{"url":"https://getapib.org/image/a.png"},{"url":"https://getapib.org/image/b.png","revised_prompt":"cat"}],"usage":{"total_tokens":1}}`

	for _, tc := range []struct {
		name, model, upstream, jsonFormat, formFormat, want string
		wantCount                                           float64
	}{
		{"links become inline images by default", "gpt-image-2", twoLinks, "", "", `{"created":1792057170,"provider":"xinmeng","data":[
			{"b64_json":"Zmlyc3Q="},{"revised_prompt":"cat","b64_json":"c2Vjb25k"}],"usage":{"total_tokens":1}}`, 2},
		{"links become our media when the client asks for url", "midjourney-v8.2", twoLinks, "url", "", `{"created":1792057170,"provider":"xinmeng","data":[
			{"url":"https://assets.example/media/reference-media/1.png"},
			{"url":"https://assets.example/media/reference-media/2.png","revised_prompt":"cat"}],"usage":{"total_tokens":1}}`, 2},
		{"multipart edit form asks for url", "gpt-image-2", `{"data":[{"url":"https://getapib.org/image/a.png"}]}`, "", "url",
			`{"data":[{"url":"https://assets.example/media/reference-media/1.png"}]}`, 1},
		{"explicit b64_json inlines links", "gpt-image-2", `{"data":{"url":"https://getapib.org/image/a.png"}}`, "b64_json", "",
			`{"data":{"b64_json":"Zmlyc3Q="}}`, 1},
		{"data URL links are decoded without a download", "gpt-image-2", `{"data":[{"url":"data:image/png;base64,Zmlyc3Q="}]}`, "", "",
			`{"data":[{"b64_json":"Zmlyc3Q="}]}`, 1},
		{"a link repeating an inline image is dropped", "gpt-image-2", `{"data":[{"url":"https://getapib.org/image/x.png"},{"b64_json":"Zmlyc3Q="}]}`, "", "",
			`{"data":[{"b64_json":"Zmlyc3Q="}]}`, 1},
		{"inline images are forwarded unchanged", "gpt-image-2", `{"data":[{"b64_json":"Zmlyc3Q="}]}`, "url", "",
			`{"data":[{"b64_json":"Zmlyc3Q="}]}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubXinMengMedia(t, results)
			c, recorder, resp, info := newImageTestContext(t, tc.upstream, "application/json", false)
			if tc.formFormat != "" {
				c.Request.MultipartForm = &multipart.Form{Value: map[string][]string{"response_format": {tc.formFormat}}}
			}
			info.UpstreamModelName = tc.model
			info.Request = &dto.ImageRequest{Model: tc.model, ResponseFormat: tc.jsonFormat}
			info.PriceData.UsePrice = true
			info.PriceData.AddOtherRatio("n", 3)

			_, apiErr := OpenaiImageHandler(c, info, resp)
			require.Nil(t, apiErr)
			assert.JSONEq(t, tc.want, recorder.Body.String())
			assert.NotContains(t, recorder.Body.String(), "getapib")
			assert.Equal(t, tc.wantCount, info.PriceData.OtherRatios()["n"])
		})
	}

	t.Run("delivery failure hides the upstream host", func(t *testing.T) {
		stubXinMengMedia(t, results)
		downloadImageResult = func(_ context.Context, sourceURL string) ([]byte, error) {
			return nil, fmt.Errorf("Get %q: timeout", sourceURL)
		}
		c, recorder, resp, info := newImageTestContext(t, twoLinks, "application/json", false)
		info.UpstreamModelName = "gpt-image-2"
		info.Request = &dto.ImageRequest{Model: "gpt-image-2"}

		_, apiErr := OpenaiImageHandler(c, info, resp)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
		assert.NotContains(t, apiErr.Error(), "getapib")
		assert.Empty(t, recorder.Body.String())
		// 502 is in the automatic retry ranges; retrying would make the upstream
		// generate (and charge for) the images again.
		decision := service.DecideRelayRetry(c, apiErr, 2)
		assert.Equal(t, "stop", decision.Action)
		assert.Equal(t, "non_retryable_error", decision.Reason)
	})
}

func TestImageEditRequestURL(t *testing.T) {
	for _, tc := range []struct {
		model, baseURL, want string
	}{
		{"doubao-seedream-5-0-pro", "https://www.jimengvip.online", "https://www.jimengvip.online/v1/images/generations"},
		{"midjourney-v8.2", "https://www.jimengvip.online", "https://www.jimengvip.online/v1/images/generations"},
		{"gpt-image-1", "https://api.openai.com", "https://api.openai.com/v1/images/edits"},
	} {
		info := &relaycommon.RelayInfo{
			RelayMode:      relayconstant.RelayModeImagesEdits,
			RelayFormat:    types.RelayFormatOpenAIImage,
			RequestURLPath: "/v1/images/edits",
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelBaseUrl:    tc.baseURL,
				ChannelType:       1,
				UpstreamModelName: tc.model,
			},
		}
		url, err := (&Adaptor{}).GetRequestURL(info)
		require.NoError(t, err)
		assert.Equal(t, tc.want, url, tc.model)
	}
}

// XinMeng draws a malformed Midjourney aspect_ratio as 1:1 and still charges,
// and answers a bad response_format in English, so both are refused in Chinese
// before anything is stored or sent. Seedream keeps its own ratio values.
func TestXinMengImageOptionsAreCheckedFirst(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		body string
		want string
	}{
		{`{"model":"midjourney-v8.2","prompt":"p","aspect_ratio":"auto","image_urls":["data:image/png;base64,iVBORw0KGgo="]}`, `aspect_ratio 格式不对，收到的是 "auto"`},
		{`{"model":"midjourney-v8.2","prompt":"p","aspect_ratio":"9：16"}`, "aspect_ratio 格式不对"},
		{`{"model":"midjourney-v8.2","prompt":"p","aspect_ratio":"1.5:1"}`, "aspect_ratio 格式不对"},
		{`{"model":"midjourney-v8.2","prompt":"p","aspect_ratio":"0:1"}`, "aspect_ratio 格式不对"},
		{`{"model":"midjourney-v8.2","prompt":"p","aspect_ratio":16}`, "aspect_ratio 要写成字符串"},
		{`{"model":"midjourney-v8.2","prompt":"p","response_format":"png"}`, `response_format 只能是 url 或 b64_json，收到的是 "png"`},
		{`{"model":"midjourney-v8.2","prompt":"p","image_urls":"not-a-url-or-b64!"}`, "参考图无法识别"},
		{`{"model":"midjourney-v8.2","prompt":"p","image_urls":[{"url":"https://a.example/1.png"}]}`, "参考图格式不对"},
	} {
		uploads := stubXinMengMedia(t, nil)
		var request dto.ImageRequest
		require.NoError(t, common.Unmarshal([]byte(tc.body), &request))
		_, err := (&Adaptor{}).ConvertImageRequest(newXinMengJSONContext("/v1/images/generations"), xinMengInfo(relayconstant.RelayModeImagesGenerations, request.Model), request)
		var apiErr *types.NewAPIError
		require.ErrorAs(t, err, &apiErr, tc.body)
		assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode, tc.body)
		assert.True(t, types.IsSkipRetryError(apiErr), tc.body)
		assert.Contains(t, apiErr.Error(), tc.want, tc.body)
		assert.Contains(t, apiErr.Error(), "不扣费", tc.body)
		assert.Empty(t, *uploads, tc.body)
	}

	for _, tc := range []struct{ model, body, want string }{
		{"midjourney-v8.2", `{"model":"midjourney-v8.2","prompt":"p","aspect_ratio":" 21:9 ","response_format":"url"}`, `{"model":"midjourney-v8.2","prompt":"p","response_format":"url","aspect_ratio":"21:9"}`},
		{"midjourney-v8.2", `{"model":"midjourney-v8.2","prompt":"p","aspect_ratio":""}`, `{"model":"midjourney-v8.2","prompt":"p"}`},
		{"doubao-seedream-5-0-pro", `{"model":"doubao-seedream-5-0-pro","prompt":"p","aspect_ratio":"auto"}`, `{"model":"doubao-seedream-5-0-pro","prompt":"p","aspect_ratio":"auto"}`},
	} {
		stubXinMengMedia(t, nil)
		var request dto.ImageRequest
		require.NoError(t, common.Unmarshal([]byte(tc.body), &request))
		converted, err := (&Adaptor{}).ConvertImageRequest(newXinMengJSONContext("/v1/images/generations"), xinMengInfo(relayconstant.RelayModeImagesGenerations, tc.model), request)
		require.NoError(t, err, tc.body)
		encoded, err := common.Marshal(converted)
		require.NoError(t, err)
		assert.JSONEq(t, tc.want, string(encoded), tc.body)
	}

	uploads := stubXinMengMedia(t, nil)
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	require.NoError(t, writer.WriteField("model", "midjourney-v8.2"))
	require.NoError(t, writer.WriteField("prompt", "p"))
	require.NoError(t, writer.Close())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body.Bytes()))
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	_, err := (&Adaptor{}).ConvertImageRequest(c, xinMengInfo(relayconstant.RelayModeImagesEdits, "midjourney-v8.2"), dto.ImageRequest{Model: "midjourney-v8.2", Prompt: "p"})
	var apiErr *types.NewAPIError
	require.ErrorAs(t, err, &apiErr)
	assert.Contains(t, apiErr.Error(), "图片编辑接口需要参考图")
	assert.Empty(t, *uploads)
}
