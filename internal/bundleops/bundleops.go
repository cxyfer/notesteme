package bundleops

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cxyfer/notesteme/internal/bundle"
	"github.com/cxyfer/notesteme/internal/profile"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
)

const (
	// ExecutorImport 是匯入的產出在 stage_runs 的 executor（BND-R8）。
	ExecutorImport = "import"
	// FormatNote 是 bundle 中筆記的格式（Markdown 本文；產品內部的 note 產出是 notesteme-note+json）。
	FormatNote = "text/markdown"
	// MaxBundleFrame 是 bundle 中畫面編號的上限（三位數，BND-R1）。
	MaxBundleFrame = 999
	// MaxTimeMS 是匯入的時間上限（一週），避免不合理的時間值。
	MaxTimeMS = 7 * 24 * 3600 * 1000
)

// BND-R9 的錯誤代碼。
const (
	CodeBundleItemExists  = "bundle_item_exists"
	CodeBundleItemInTrash = "bundle_item_in_trash"
)

// 產出種類常數（對應 internal/bundle.Kinds）。
const (
	KindTranscript      = "transcript"
	KindNote            = "note"
	KindChapters        = "chapters"
	KindSponsorSegments = "sponsor_segments"
	KindFrames          = "frames"
)

var (
	// UUIDPattern 驗證實例 ID 格式（BND-R1）。
	UUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	// SHA256Pattern 驗證本機影音內容雜湊格式。
	SHA256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Export 是匯出的結果：已經驗證（損毀、名稱、洩漏），Stream 寫出 zip。
type Export struct {
	// Name 是下載的檔名（<代號清理後>.notesteme.zip）。
	Name string
	Item store.Item
	plan *bundle.Plan
}

// NewExport 建立已準備妥當的匯出結果。
func NewExport(name string, item store.Item, plan *bundle.Plan) Export {
	return Export{Name: name, Item: item, plan: plan}
}

// Stream 把 zip 寫到 w（NFR-RES-3）：字幕等產出檔與畫面逐段從檔案複製，不把整份 bundle 組在記憶體中。
// 回傳錯誤時 zip 不完整。
func (e *Export) Stream(w io.Writer) error { return e.plan.Stream(w) }

// Bytes 回傳整份 zip（測試與小型的呼叫端用；API 用 Stream）。
func (e *Export) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	if err := e.plan.Stream(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ConflictError 是影音已經存在或在垃圾桶中（BND-R9，409）。
type ConflictError struct {
	Code    string
	Message string
	// ItemID 是已存在的影音（只有 bundle_item_exists 才有；垃圾桶中的影音不回傳 ID）。
	ItemID string
}

func (e *ConflictError) Error() string { return e.Message }

// ImportRequest 是匯入的請求。
type ImportRequest struct {
	Data   []byte
	Limits bundle.Limits
	// AddVersions 是 on_existing=add_versions：影音已經存在時把產出加成新版本（BND-R9）。
	AddVersions bool
}

// ImportResult 是匯入的結果（BND-R3：{item: {id, ref, title}, imported, skipped}）。
type ImportResult struct {
	Item     store.Item
	Ref      string
	Imported int
	Skipped  int
}

// FileName 是代號轉成的檔名（BND-R1）：英數字、-、_ 之外的字元換成 -，最多 80 字元，加上 .notesteme.zip。
func FileName(ref string) string {
	var b strings.Builder
	for _, r := range ref {
		if b.Len() >= 80 {
			break
		}
		if r < 0x80 && (r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	name := b.String()
	if name == "" {
		name = "item"
	}
	return name + ".notesteme.zip"
}

// FrameName 產生 bundle 中畫面的檔名（<frames-id>-<nnn>.jpg）。
func FrameName(framesID string, n int) string { return fmt.Sprintf("%s-%03d.jpg", framesID, n) }

// BaseName 取路徑的最後一段（/ 與 \ 都當成分隔字元）。
func BaseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		p = p[i+1:]
	}
	return p
}

// TruncateRunes 確保字串為合法 UTF-8 並截斷至最多 n 個 rune。
func TruncateRunes(s string, n int) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// ValidLocalName 檢查 source_name 能不能當成本機影音的 key（不含路徑分隔字元與控制字元）。
func ValidLocalName(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 255 || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return false
		}
	}
	return true
}

// ParseDate 解析 bundle manifest 的發佈日期（RFC3339 或 YYYY-MM-DD）。
func ParseDate(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// FileSum 以串流計算檔案的大小與 sha256。
func FileSum(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// WriteFileSync 以 0600 獨佔建立檔案、寫入資料並 fsync（BND N3）。
func WriteFileSync(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// StageForArtifact 是產出對應的步驟（BND-R8）；edited 沒有對應的步驟。
func StageForArtifact(kind, variant string) string {
	switch kind {
	case KindTranscript:
		switch subtitle.Variant(variant) {
		case subtitle.VariantSource:
			return profile.StageTranscript
		case subtitle.VariantNormalized:
			return profile.StageNormalize
		case subtitle.VariantSegmented:
			return profile.StageSegment
		case subtitle.VariantCorrected:
			return profile.StageCorrect
		case subtitle.VariantTranslated:
			return profile.StageTranslate
		case subtitle.VariantProofread:
			return profile.StageProofread
		case subtitle.VariantEdited:
			return ""
		}
		return ""
	case KindNote:
		return profile.StageNote
	case KindChapters:
		return profile.StageChapters
	case KindSponsorSegments:
		return profile.StageSponsorBlock
	case KindFrames:
		return profile.StageFrames
	}
	return ""
}

// IsFilePlatform 回報平台是否為本機檔案類型（local 或 subtitle）。
func IsFilePlatform(platform string) bool {
	return platform == source.PlatformLocal || platform == source.PlatformSubtitle
}

// ValidateManifestItem 驗證 bundle manifest 的 item 欄位跨欄位規則（BND-R4）。
func ValidateManifestItem(mi bundle.Item) error {
	if IsFilePlatform(mi.Platform) && !SHA256Pattern.MatchString(mi.ExternalID) {
		return &bundle.Error{Code: bundle.CodeInvalid, Entry: bundle.ManifestName, Path: "item.external_id",
			Message: "manifest.json 不符合格式：item.external_id：本機影音必須是內容的 sha256。"}
	}
	if mi.Platform == source.PlatformBilibili && mi.Part < 1 {
		return &bundle.Error{Code: bundle.CodeInvalid, Entry: bundle.ManifestName, Path: "item.part",
			Message: "manifest.json 不符合格式：item.part：Bilibili 影片必須有分P。"}
	}
	return nil
}

// Invalid 建立 bundle 內容無效的錯誤，並對 entry 名稱做安全顯示處理。
func Invalid(entry, format string, args ...any) *bundle.Error {
	s := bundle.ShowEntry(entry)
	return &bundle.Error{Code: bundle.CodeInvalid, Entry: s, Message: fmt.Sprintf(format, append([]any{s}, args...)...)}
}

// ErrContent 回報 bundle 中的某個檔案不符合預期格式。
func ErrContent(path, what string) *bundle.Error {
	return Invalid(path, "bundle 中的檔案「%s」不是有效的%s，已拒絕匯入。", what)
}

func existsMessage(ref string) string {
	return fmt.Sprintf("這部影音已在媒體庫中（%s）。要把 bundle 的產出加成新版本，請加上 on_existing=add_versions。", ref)
}

// ExistsConflict 是 bundle_item_exists：帶已存在的影音 ID，client 可以連到它。
// it 在垃圾桶中時改回 bundle_item_in_trash（不帶 ID）；ID 是空的（競態下讀不到）時省略。
func ExistsConflict(it store.Item) *ConflictError {
	if it.DeletedAt != nil {
		return TrashConflict()
	}
	return &ConflictError{Code: CodeBundleItemExists, Message: existsMessage(source.Ref(it.Platform, it.ExternalID, it.Part)), ItemID: it.ID}
}

// TrashConflict 回報影音在垃圾桶中而無法匯入的衝突錯誤。
func TrashConflict() *ConflictError {
	return &ConflictError{Code: CodeBundleItemInTrash, Message: "這部影音在垃圾桶中。請先還原或永久刪除後再匯入。"}
}

// Conflict 依 BND-R9 判斷能不能匯入到既有的影音。
func Conflict(it store.Item, found, addVersions bool) error {
	if !found {
		return nil
	}
	if it.DeletedAt != nil {
		return TrashConflict()
	}
	if !addVersions {
		return ExistsConflict(it)
	}
	return nil
}
