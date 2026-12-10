package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cxyfer/notesteme/internal/pipeline"
	"github.com/cxyfer/notesteme/internal/store"
)

// stageView 是 API 回應中步驟的欄位（只列出 CLI 會用到的）。
type stageView struct {
	Stage       string            `json:"stage"`
	Status      store.StageStatus `json:"status"`
	BlockReason string            `json:"block_reason"`
	ErrorClass  string            `json:"error_class"`
	NotBefore   *time.Time        `json:"not_before"`
	Message     string            `json:"message"`
	Actions     []string          `json:"actions"`
}

// itemView 是 GET /api/items/{id} 回應中 CLI 會用到的欄位。
type itemView struct {
	ID     string      `json:"id"`
	Ref    string      `json:"ref"`
	Title  string      `json:"title"`
	URL    string      `json:"url"`
	Stages []stageView `json:"stages"`
}

// label 是顯示用的名稱：優先用影音代號。
func (v itemView) label() string {
	if v.Ref != "" {
		return v.Ref
	}
	return v.ID
}

// refPrefix 找出影音代號（steps.md 第 2 節）；其他字串視為影音 ID。
var refPrefix = regexp.MustCompile(`^(yt|bili|pod|local|sub):`)

// resolveItem 把 <item> 換成影音 ID：影音代號先查清單；其他字串直接當成 ID。
func (s *session) resolveItem(ctx context.Context, arg string) (string, error) {
	if !refPrefix.MatchString(arg) {
		return arg, nil
	}
	var found string
	err := s.walkItemPages(ctx, nil, func(page itemsPage) (bool, error) {
		for _, raw := range page.Items {
			var it struct {
				ID  string `json:"id"`
				Ref string `json:"ref"`
			}
			if err := json.Unmarshal(raw, &it); err != nil {
				return false, fmt.Errorf("回應不是預期的 JSON：%w", err)
			}
			if it.Ref == arg {
				found = it.ID
				return true, nil
			}
		}
		return false, nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", &apiError{Status: http.StatusNotFound, Code: "not_found", Message: fmt.Sprintf("找不到影音 %s。", arg)}
	}
	return found, nil
}

// itemsPage 是 GET /api/items 的一頁；Items 保留原始 JSON，--json 輸出才能以 API 的回應為準（CLI-R5）。
type itemsPage struct {
	Items      []json.RawMessage `json:"items"`
	Total      int               `json:"total"`
	NextCursor string            `json:"next_cursor"`
	// Raw 是這一頁的原始回應。
	Raw []byte `json:"-"`
}

// maxItemPages 是讀取清單時最多讀幾頁，避免 server 異常（游標一直不結束）時無窮迴圈。
const maxItemPages = 10000

// walkItemPages 從第一頁開始依 next_cursor 讀到最後一頁；fn 回傳 true 時提前結束。
// params 是篩選條件（status、channel 等），每一頁都帶著，游標只在相同的篩選條件下有效。
func (s *session) walkItemPages(ctx context.Context, params url.Values, fn func(itemsPage) (stop bool, err error)) error {
	q := url.Values{}
	for k, v := range params {
		q[k] = v
	}
	q.Set("limit", "200")
	prev := ""
	for range maxItemPages {
		raw, _, err := s.be.call(ctx, http.MethodGet, "/api/items?"+q.Encode(), nil)
		if err != nil {
			return err
		}
		var page itemsPage
		if err := json.Unmarshal(raw, &page); err != nil {
			return fmt.Errorf("回應不是預期的 JSON：%w", err)
		}
		page.Raw = raw
		if stop, err := fn(page); err != nil || stop {
			return err
		}
		if page.NextCursor == "" {
			return nil
		}
		if page.NextCursor == prev {
			return fmt.Errorf("server 回傳了重複的游標，無法讀完清單")
		}
		prev = page.NextCursor
		q.Set("cursor", page.NextCursor)
	}
	return fmt.Errorf("清單超過 %d 頁，已停止讀取", maxItemPages)
}

// fetchItem 取得影音詳情，同時回傳原始的 JSON 物件（輸出以 API 的回應為準，CLI-R5）。
func (s *session) fetchItem(ctx context.Context, id string) (itemView, map[string]json.RawMessage, error) {
	raw, _, err := s.be.call(ctx, http.MethodGet, "/api/items/"+url.PathEscape(id), nil)
	if err != nil {
		return itemView{}, nil, err
	}
	return decodeItem(raw)
}

func decodeItem(raw []byte) (itemView, map[string]json.RawMessage, error) {
	var v itemView
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, nil, fmt.Errorf("回應不是預期的 JSON：%w", err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return v, nil, fmt.Errorf("回應不是預期的 JSON：%w", err)
	}
	return v, obj, nil
}

// stageSummary 是 `stage=status` 的文字，依步驟順序。
func stageSummary(stages []stageView) string {
	parts := make([]string, 0, len(stages))
	for _, st := range stages {
		parts = append(parts, st.Stage+"="+string(st.Status))
	}
	return strings.Join(parts, " ")
}

// printJSON 輸出一行 JSON。
func (s *session) printJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(s.stdout, "%s\n", raw)
	return err
}

// printRaw 原樣輸出 API 的回應（補上結尾換行）。
func (s *session) printRaw(raw []byte) {
	_, _ = s.stdout.Write(raw)
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		fmt.Fprintln(s.stdout)
	}
}

// printItemText 輸出影音詳情的文字版本。
func (s *session) printItemText(v itemView) {
	fmt.Fprintf(s.stdout, "%s\t%s\n", v.label(), v.Title)
	if v.URL != "" {
		fmt.Fprintf(s.stdout, "  網址：%s\n", v.URL)
	}
	for _, st := range v.Stages {
		fmt.Fprintf(s.stdout, "  %-10s %s", st.Stage, st.Status)
		// skipped 與 blocked 有原因時一併顯示，例如 `skipped（not_configured）`。
		if st.BlockReason != "" && (st.Status == store.StatusSkipped || st.Status == store.StatusBlocked) {
			fmt.Fprintf(s.stdout, "（%s）", st.BlockReason)
		}
		if st.Message != "" {
			fmt.Fprintf(s.stdout, "：%s", st.Message)
		}
		fmt.Fprintln(s.stdout)
	}
}

// ---- items 子命令 ----

// parseItems 解析 `items ls | show | rerun | rm | restore | continue | attach-media`。
func parseItems(args []string) (*plan, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return nil, usagef("items 需要子命令：ls、show、rerun、rm、restore、continue 或 attach-media。")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "ls":
		return parseItemsLs(rest)
	case "show":
		return parseItemsShow(rest)
	case "rerun":
		return parseItemsRerun(rest)
	case "rm":
		return parseItemsRm(rest)
	case "restore":
		return parseItemsRestore(rest)
	case "continue":
		return parseItemsContinue(rest)
	case "attach-media":
		return parseItemsAttachMedia(rest)
	}
	return nil, usagef("不認得的子命令 items %s。", sub)
}

func parseItemsLs(args []string) (*plan, error) {
	g := &globals{}
	fs := newFlagSet("items ls", g)
	status := fs.String("status", "", "依步驟狀態篩選（<stage>=<status>，多個以逗號分隔；同一步驟為 OR，不同步驟為 AND）")
	channel := fs.String("channel", "", "依頻道 ID 篩選")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return nil, err
	}
	if len(pos) != 0 {
		return nil, usagef("items ls 不接受位置參數：%q。", pos[0])
	}
	params := url.Values{}
	if *status != "" {
		for _, v := range strings.Split(*status, ",") {
			stage, st, ok := strings.Cut(strings.Replace(strings.TrimSpace(v), ":", "=", 1), "=")
			if !ok || !pipeline.ValidStage(stage) || !pipeline.ValidStatus(st) {
				return nil, usagef("--status 的格式是 <步驟>=<狀態>（步驟：%s），收到 %q。", strings.Join(pipeline.Stages, "、"), v)
			}
			// API 的格式是 <步驟>:<狀態>。
			params.Add("status", stage+":"+st)
		}
	}
	if *channel != "" {
		params.Set("channel", *channel)
	}
	return &plan{g: g, run: func(ctx context.Context, s *session) (int, error) {
		// 一直讀到沒有 next_cursor 為止：清單由新到舊，超過一頁時不能只看第一頁。
		var items []json.RawMessage
		total, pages := 0, 0
		var firstRaw []byte
		err := s.walkItemPages(ctx, params, func(p itemsPage) (bool, error) {
			if pages == 0 {
				firstRaw = p.Raw
			}
			items = append(items, p.Items...)
			total = p.Total
			pages++
			return false, nil
		})
		if err != nil {
			return 0, err
		}
		if g.json {
			// 只有一頁時原樣輸出 API 的回應（CLI-R5）；多頁時合併成同樣形狀的 JSON（沒有 next_cursor）。
			if pages == 1 {
				s.printRaw(firstRaw)
				return exitOK, nil
			}
			if items == nil {
				items = []json.RawMessage{}
			}
			return exitOK, s.printJSON(struct {
				Items []json.RawMessage `json:"items"`
				Total int               `json:"total"`
			}{items, total})
		}
		for _, raw := range items {
			var it itemView
			if err := json.Unmarshal(raw, &it); err != nil {
				return 0, fmt.Errorf("回應不是預期的 JSON：%w", err)
			}
			fmt.Fprintf(s.stdout, "%s\t%s\n", it.label(), it.Title)
		}
		return exitOK, nil
	}}, nil
}

func parseItemsShow(args []string) (*plan, error) {
	g := &globals{}
	fs := newFlagSet("items show", g)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return nil, err
	}
	if len(pos) != 1 {
		return nil, usagef("items show 需要一個 <item>。")
	}
	arg := pos[0]
	return &plan{g: g, run: func(ctx context.Context, s *session) (int, error) {
		id, err := s.resolveItem(ctx, arg)
		if err != nil {
			return 0, err
		}
		raw, _, err := s.be.call(ctx, http.MethodGet, "/api/items/"+url.PathEscape(id), nil)
		if err != nil {
			return 0, err
		}
		code, err := s.printDetail(raw)
		if err != nil || s.g.json {
			return code, err
		}
		s.printOutputs(ctx, id)
		return code, nil
	}}, nil
}

// printOutputs 在文字模式的影音詳情之後列出已寫出的輸出檔（OUT-R11）。
// 只是補充資訊：伺服器比較舊、沒有這個路由，或讀取失敗時略過，不影響結束碼。
func (s *session) printOutputs(ctx context.Context, id string) {
	raw, _, err := s.be.call(ctx, http.MethodGet, "/api/items/"+url.PathEscape(id)+"/outputs", nil)
	if err != nil {
		return
	}
	var body struct {
		Outputs []struct {
			Path   string `json:"path"`
			Target string `json:"target"`
			Format string `json:"format"`
			Lang   string `json:"lang"`
		} `json:"outputs"`
	}
	if json.Unmarshal(raw, &body) != nil || len(body.Outputs) == 0 {
		return
	}
	fmt.Fprintln(s.stdout, "  輸出檔：")
	for _, o := range body.Outputs {
		fmt.Fprintf(s.stdout, "    %s\t%s\t%s\t%s\n", o.Target, o.Format, o.Lang, o.Path)
	}
}

// printDetail 輸出影音詳情：--json 時原樣輸出 API 的回應。
func (s *session) printDetail(raw []byte) (int, error) {
	if s.g.json {
		s.printRaw(raw)
		return exitOK, nil
	}
	v, _, err := decodeItem(raw)
	if err != nil {
		return 0, err
	}
	s.printItemText(v)
	return exitOK, nil
}

// parseChunkList 解析 --chunks 字串（支援單號與區間，如 "1,3-5"），回傳遞增去重的正整數清單。
func parseChunkList(raw string) ([]int, error) {
	seen := map[int]bool{}
	var out []int
	for _, tok := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if tok == "" {
			continue
		}
		if aStr, bStr, hasDash := strings.Cut(tok, "-"); hasDash {
			a, err1 := strconv.Atoi(aStr)
			b, err2 := strconv.Atoi(bStr)
			if err1 != nil || err2 != nil || a < 1 || b < a || b-a > 1000 {
				return nil, usagef("--chunks 格式不正確：%q（請用正整數或區間，例如 1,3-5）。", tok)
			}
			for n := a; n <= b; n++ {
				if !seen[n] {
					seen[n] = true
					out = append(out, n)
				}
			}
			continue
		}
		n, err := strconv.Atoi(tok)
		if err != nil || n < 1 {
			return nil, usagef("--chunks 格式不正確：%q（請用正整數或區間，例如 1,3-5）。", tok)
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return nil, usagef("--chunks 不能是空的。")
	}
	slices.Sort(out)
	return out, nil
}

// firstPendingStage 依 pipeline.Stages 順序回傳第一個狀態為 pending 的步驟名稱；全數非 pending 時回傳空字串。
func firstPendingStage(stages []stageView) string {
	byStage := make(map[string]store.StageStatus, len(stages))
	for _, st := range stages {
		byStage[st.Stage] = st.Status
	}
	for _, name := range pipeline.Stages {
		if byStage[name] == store.StatusPending {
			return name
		}
	}
	return ""
}

func parseItemsRerun(args []string) (*plan, error) {
	g := &globals{}
	fs := newFlagSet("items rerun", g)
	from := fs.String("from", "", "從哪個步驟開始重新處理；省略時自動從第一個 pending 步驟續跑")
	until := fs.String("until", "", "做到哪個步驟為止（含）："+strings.Join(pipeline.Stages, "、"))
	profile := fs.String("profile", "", "改用的處理方案名稱")
	chunksRaw := fs.String("chunks", "", "只重送指定的 chunk 編號（例如 1,3-5，限 LLM 步驟）")
	wait := fs.Bool("wait", false, "等到指定步驟完成或停住才結束")
	timeout := fs.Duration("timeout", defaultWaitTimeout, "--wait 的等待上限")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return nil, err
	}
	if len(pos) != 1 {
		return nil, usagef("items rerun 需要一個 <item>。")
	}
	if *from != "" && !pipeline.ValidStage(*from) {
		return nil, usagef("--from 必須是 %s 其中之一，收到 %q。", strings.Join(pipeline.Stages, "、"), *from)
	}
	if *until != "" && !pipeline.ValidStage(*until) {
		return nil, usagef("--until 必須是 %s 其中之一，收到 %q。", strings.Join(pipeline.Stages, "、"), *until)
	}
	if *from != "" && *until != "" && slices.Index(pipeline.Stages, *from) > slices.Index(pipeline.Stages, *until) {
		return nil, usagef("--from（%s）不能在 --until（%s）之後。", *from, *until)
	}
	var chunks []int
	if *chunksRaw != "" {
		chunks, err = parseChunkList(*chunksRaw)
		if err != nil {
			return nil, err
		}
	}
	if fs.Changed("timeout") && !*wait {
		return nil, usagef("--timeout 需要搭配 --wait。")
	}
	if *timeout <= 0 {
		return nil, usagef("--timeout 必須大於 0。")
	}
	arg, stage, untilStage, profName, doWait := pos[0], *from, *until, *profile, *wait
	opts := waitOpts{until: untilStage, timeout: *timeout}
	return &plan{g: g, run: func(ctx context.Context, s *session) (int, error) {
		id, err := s.resolveItem(ctx, arg)
		if err != nil {
			return 0, err
		}
		start := stage
		if start == "" {
			curRaw, _, err := s.be.call(ctx, http.MethodGet, "/api/items/"+url.PathEscape(id), nil)
			if err != nil {
				return 0, err
			}
			v, _, err := decodeItem(curRaw)
			if err != nil {
				return 0, err
			}
			start = firstPendingStage(v.Stages)
			if start == "" {
				return 0, &apiError{
					Status:  http.StatusUnprocessableEntity,
					Code:    "invalid_request",
					Message: "這部影音沒有待處理（pending）的步驟，請以 --from 指定重跑起點。",
				}
			}
		}
		body := map[string]any{"from": start}
		if untilStage != "" {
			body["until"] = untilStage
		}
		if profName != "" {
			body["profile"] = profName
		}
		if len(chunks) > 0 {
			body["chunks"] = chunks
		}
		raw, _, err := s.be.call(ctx, http.MethodPost, "/api/items/"+url.PathEscape(id)+"/rerun", body)
		if err != nil {
			return 0, err
		}
		if !doWait {
			return s.printDetail(raw)
		}
		code, err := s.waitFor(ctx, []ingested{{id: id}}, opts)
		if err != nil {
			return 0, err
		}
		finalRaw, _, err := s.be.call(ctx, http.MethodGet, "/api/items/"+url.PathEscape(id), nil)
		if err != nil {
			return 0, err
		}
		if _, err := s.printDetail(finalRaw); err != nil {
			return 0, err
		}
		return code, nil
	}}, nil
}

func parseItemsAttachMedia(args []string) (*plan, error) {
	g := &globals{}
	fs := newFlagSet("items attach-media", g)
	upload := fs.Bool("upload", false, "以 multipart 上傳本機影音檔到伺服器")
	offsetMS := fs.Int64("offset-ms", 0, "同時套用的字幕時間位移（毫秒）")
	alignSilence := fs.Bool("align-silence", false, "同時依本機／上傳音訊的靜音邊界對齊字幕（±500ms）")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return nil, err
	}
	if len(pos) != 2 {
		return nil, usagef("items attach-media 需要 <item> 與 <path|url>。")
	}
	arg, target := pos[0], pos[1]
	hasOffset := fs.Changed("offset-ms")
	offsetVal := *offsetMS
	doUpload := *upload
	doAlign := *alignSilence

	isURL := strings.Contains(target, "://")
	if doUpload && isURL {
		return nil, usagef("--upload 只能搭配本機檔案路徑使用。")
	}
	if isURL && doAlign {
		return nil, usagef("--align-silence 只支援本機或上傳的影音檔。")
	}
	var absPath string
	if !isURL {
		absPath, err = filepath.Abs(target)
		if err != nil {
			return nil, usagef("路徑 %q 不正確：%v。", target, err)
		}
	}

	return &plan{g: g, run: func(ctx context.Context, s *session) (int, error) {
		id, err := s.resolveItem(ctx, arg)
		if err != nil {
			return 0, err
		}
		endpoint := "/api/items/" + url.PathEscape(id) + "/media"
		be := s.be
		if doAlign || doUpload {
			be = s.be.withHeaderTimeout(attachMediaTimeout)
		}
		var raw []byte
		if doUpload {
			raw, err = s.uploadAttachMedia(ctx, be, endpoint, absPath, hasOffset, offsetVal, doAlign)
		} else {
			body := map[string]any{}
			if isURL {
				body["url"] = target
			} else {
				body["path"] = absPath
			}
			if hasOffset {
				body["offset_ms"] = offsetVal
			}
			if doAlign {
				body["align_silence"] = true
			}
			raw, _, err = be.call(ctx, http.MethodPost, endpoint, body)
		}
		if err != nil {
			return 0, err
		}
		return s.printDetail(raw)
	}}, nil
}

func (s *session) uploadAttachMedia(ctx context.Context, be *backend, endpoint, path string, hasOffset bool, offsetMS int64, alignSilence bool) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("無法開啟 %s：%w", path, errUnwrapPath(err))
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("無法讀取 %s：%w", path, errUnwrapPath(err))
	}
	if !fi.Mode().IsRegular() {
		return nil, usagef("%s 不是一般檔案。", path)
	}

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	contentType := mw.FormDataContentType()
	go func() {
		var werr error
		defer func() {
			if werr != nil {
				_ = pw.CloseWithError(werr)
				return
			}
			if cerr := mw.Close(); cerr != nil {
				_ = pw.CloseWithError(cerr)
				return
			}
			_ = pw.Close()
		}()
		if hasOffset {
			if werr = mw.WriteField("offset_ms", strconv.FormatInt(offsetMS, 10)); werr != nil {
				return
			}
		}
		if alignSilence {
			if werr = mw.WriteField("align_silence", "true"); werr != nil {
				return
			}
		}
		fw, err := mw.CreateFormFile("file", filepath.Base(path))
		if err != nil {
			werr = err
			return
		}
		if _, err := io.Copy(fw, f); err != nil {
			werr = err
			return
		}
	}()
	raw, _, err := be.callStream(ctx, http.MethodPost, endpoint, contentType, pr)
	_ = pr.Close()
	return raw, err
}
