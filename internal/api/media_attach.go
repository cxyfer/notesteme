package api

import (
	"context"
	"errors"
	"net/http"
	"os"

	"github.com/danielgtaylor/huma/v2"

	"github.com/cxyfer/notesteme/internal/auth"
	"github.com/cxyfer/notesteme/internal/media"
	"github.com/cxyfer/notesteme/internal/pathguard"
	"github.com/cxyfer/notesteme/internal/pipeline"
)

func (rt *routes) registerMediaAttach(api huma.API) {
	registerScoped(api, huma.Operation{
		OperationID:   "items-attach-media",
		Method:        http.MethodPost,
		Path:          "/api/items/{id}/media",
		Summary:       "為純字幕項目關聯本機、上傳或線上影音媒體，並可同步對齊字幕時間軸",
		Description:   "支援 JSON（path 或 url，擇一）以及 multipart/form-data 上傳檔案（file，含選填 offset_ms 與 align_silence）。",
		DefaultStatus: http.StatusOK,
	}, auth.ScopeIngest, rt.attachMedia)

	registerScoped(api, huma.Operation{
		OperationID:   "items-subtitles-retime",
		Method:        http.MethodPost,
		Path:          "/api/items/{id}/subtitles/retime",
		Summary:       "同步平移或靜音對齊純字幕項目所有現行字幕變體的時間軸",
		Description:   "在單一原子交易內調整所有現行字幕變體（source、normalized、segmented、corrected、translated、proofread 等）的時間軸，並更新 sha256 與大小。",
		DefaultStatus: http.StatusOK,
	}, auth.ScopeIngest, rt.retimeSubtitles)
}

type attachMediaInput struct {
	ID   string `path:"id" doc:"影音 ID"`
	Body struct {
		Path         string `json:"path,omitempty" doc:"伺服器上本機影音檔路徑（需在 inbox 或 media_roots 之內）；與 url 擇一"`
		URL          string `json:"url,omitempty" doc:"線上影片網址（YouTube 或 Bilibili）；與 path 擇一"`
		OffsetMS     *int64 `json:"offset_ms,omitempty" doc:"關聯後同步套用的整體時間位移（毫秒）"`
		AlignSilence bool   `json:"align_silence,omitempty" doc:"關聯本機／上傳音訊後是否執行靜音邊界對齊（±500ms）"`
	}
}

type attachMediaOutput struct{ Body ItemDetail }

func (rt *routes) attachMedia(ctx context.Context, in *attachMediaInput) (*attachMediaOutput, error) {
	if err := requireScope(ctx, auth.ScopeIngest); err != nil {
		return nil, err
	}
	if rt.d.Pipeline == nil {
		return nil, rt.noPipeline(ctx)
	}
	if in.Body.Path != "" && in.Body.URL != "" {
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "url 與 path 只能擇一提供。")
	}
	if in.Body.Path == "" && in.Body.URL == "" {
		return nil, newError(http.StatusUnprocessableEntity, CodeInvalidInput, "請提供 path 或 url（擇一）。")
	}
	id, err := rt.itemID(ctx, in.ID)
	if err != nil {
		return nil, err
	}

	var d pipeline.Detail
	if in.Body.Path != "" {
		if rt.d.Paths == nil {
			return nil, newError(http.StatusForbidden, CodePathOutsideRoots, "只能讀取媒體資料夾中的檔案。")
		}
		resolved, err := rt.d.Paths.Resolve(in.Body.Path)
		if err != nil {
			return nil, newError(http.StatusForbidden, CodePathOutsideRoots, "只能讀取媒體資料夾中的檔案。")
		}
		if fi, err := os.Lstat(resolved); err == nil && !fi.Mode().IsRegular() {
			return nil, newError(http.StatusUnprocessableEntity, CodeNotAFile, "這個路徑不是一般檔案。")
		}
		d, err = rt.d.Pipeline.AttachLocalMedia(ctx, pipeline.AttachLocalMediaRequest{
			ItemID:       id,
			Path:         resolved,
			OffsetMS:     in.Body.OffsetMS,
			AlignSilence: in.Body.AlignSilence,
		})
		if err != nil {
			return nil, rt.mapMediaAttachErr(ctx, err)
		}
	} else {
		d, err = rt.d.Pipeline.AttachURLMedia(ctx, pipeline.AttachURLMediaRequest{
			ItemID:       id,
			URL:          in.Body.URL,
			OffsetMS:     in.Body.OffsetMS,
			AlignSilence: in.Body.AlignSilence,
		})
		if err != nil {
			return nil, rt.mapMediaAttachErr(ctx, err)
		}
	}
	out := toDetail(d)
	if out.HubShares, err = rt.hubShares(ctx, id); err != nil {
		return nil, rt.mapErr(ctx, err)
	}
	return &attachMediaOutput{Body: out}, nil
}

type retimeSubtitlesInput struct {
	ID   string `path:"id" doc:"影音 ID"`
	Body struct {
		OffsetMS     *int64 `json:"offset_ms,omitempty" doc:"整體時間位移（毫秒，正值延後、負值提前，最低歸零）"`
		AlignSilence bool   `json:"align_silence,omitempty" doc:"是否依已關聯本機／上傳音訊的靜音邊界對齊（±500ms）"`
	}
}

// RetimeSubtitlesResult 是重新對齊時間軸的結果。
type RetimeSubtitlesResult struct {
	ItemID       string   `json:"item_id"`
	OffsetMS     int64    `json:"offset_ms"`
	AlignSilence bool     `json:"align_silence"`
	UpdatedCount int      `json:"updated_count"`
	Artifacts    []string `json:"artifacts"`
	Variants     []string `json:"variants"`
}

type retimeSubtitlesOutput struct{ Body RetimeSubtitlesResult }

func (rt *routes) retimeSubtitles(ctx context.Context, in *retimeSubtitlesInput) (*retimeSubtitlesOutput, error) {
	if err := requireScope(ctx, auth.ScopeIngest); err != nil {
		return nil, err
	}
	if rt.d.Pipeline == nil {
		return nil, rt.noPipeline(ctx)
	}
	id, err := rt.itemID(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	res, err := rt.d.Pipeline.RetimeSubtitles(ctx, pipeline.RetimeRequest{
		ItemID:       id,
		OffsetMS:     in.Body.OffsetMS,
		AlignSilence: in.Body.AlignSilence,
	})
	if err != nil {
		return nil, rt.mapMediaAttachErr(ctx, err)
	}
	artifacts := res.Artifacts
	if artifacts == nil {
		artifacts = []string{}
	}
	variants := res.Variants
	if variants == nil {
		variants = []string{}
	}
	return &retimeSubtitlesOutput{Body: RetimeSubtitlesResult{
		ItemID:       res.ItemID,
		OffsetMS:     res.OffsetMS,
		AlignSilence: res.AlignSilence,
		UpdatedCount: res.UpdatedCount,
		Artifacts:    artifacts,
		Variants:     variants,
	}}, nil
}

func (rt *routes) mapMediaAttachErr(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, media.ErrNotMedia):
		return newError(http.StatusUnprocessableEntity, CodeUnsupportedMedia, "這個檔案沒有音訊或影片，無法新增。")
	case errors.Is(err, pipeline.ErrMediaMissing):
		return newError(http.StatusNotFound, CodeMediaMissing, err.Error())
	case errors.Is(err, pathguard.ErrOutsideRoots):
		return newError(http.StatusForbidden, CodePathOutsideRoots, "只能讀取媒體資料夾中的檔案。")
	}
	return rt.mapErr(ctx, err)
}
