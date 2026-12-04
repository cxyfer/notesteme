package app

import (
	"context"
	"errors"
	"strings"

	"github.com/cxyfer/notesteme/internal/config"
	"github.com/cxyfer/notesteme/internal/pipeline"
	"github.com/cxyfer/notesteme/internal/secrets"
	"github.com/cxyfer/notesteme/internal/source/cmdasr"
	"github.com/cxyfer/notesteme/internal/source/groq"
	"github.com/cxyfer/notesteme/internal/source/mistral"
	"github.com/cxyfer/notesteme/internal/source/supadata"
	"github.com/cxyfer/notesteme/internal/toolexec"
)

// configureSources 設定 YouTube 以外的字幕來源（Supadata、Groq、OpenAI Whisper、Mistral、command 等，SRC），
// 在 pipeline 建立前補進 deps。
//
//   - 金鑰優先順序（SEC-R1）：環境變數優先；環境變數未設定且有 services（DB + Keyring）時，
//     透過 KeyFunc 於每次執行時動態解密讀取，讓 PUT /api/settings/services 不需重啟即生效。
//   - Supadata：有環境變數或有 services 時建立；連線走 deps.HTTP（netguard），key 不寫進 log。
//   - Groq 與 OpenAI Whisper（whisper-1）：預設建立內建 client，沒有 API key 時轉錄前就回報 ErrNoKey
//     （記為 not_configured，SRC-R10）；whisper-1 共用 "openai" 的 API key（NOTESTEME_OPENAI_API_KEY 與 DB key）。
//     若設定檔 asr.providers 已定義同名 id（覆寫內建 provider），則略過建立內建 client；連線同樣走 deps.HTTP。
//   - Mistral（asr.providers.<id> 的 type: mistral）：每個設定的 provider 建立對應的 client，
//     API key 優先序為 NOTESTEME_<ID>_API_KEY > NOTESTEME_MISTRAL_API_KEY > 資料庫的 <id> key > 資料庫的 mistral key。
//   - OpenAI 相容（asr.providers.<id> 的 type: openai-compatible）：以 *groq.Client 建立（預設位址與模型為 OpenAI），
//     API key 優先序為 NOTESTEME_<ID>_API_KEY > 覆寫內建環境變數（groq/openai/whisper-1）> 資料庫 <id> key > 覆寫內建的資料庫 key。
//   - Command（asr.providers.<id> 的 type: command）：建立 *cmdasr.Client，直接使用 deps.Runner 與 env.Vars。
func (s *Server) configureSources(_ context.Context, deps *pipeline.Deps, env Env, cfg *config.Config) error {
	var supadataKeyFunc, groqKeyFunc, openaiKeyFunc func(context.Context) (string, error)
	if s.services != nil {
		svc := s.services
		supadataKeyFunc = providerKeyFunc(svc, supadata.ID)
		groqKeyFunc = providerKeyFunc(svc, groq.ID)
		openaiKeyFunc = providerKeyFunc(svc, "openai")
	}

	var shadowed map[string]config.ASRProvider
	if cfg != nil {
		shadowed = cfg.ASRProviders
	}

	// key 前後的空白（例如 .env 的結尾換行）要去掉；只有空白視為未設定，與 doctor 一致。
	if key := strings.TrimSpace(env.Vars[config.EnvSupadataAPIKey]); key != "" || supadataKeyFunc != nil {
		deps.Supadata = &supadata.Client{HTTP: deps.HTTP, APIKey: key, KeyFunc: supadataKeyFunc}
	}
	if _, ok := shadowed[groq.ID]; !ok {
		deps.Groq = &groq.Client{
			HTTP:    deps.HTTP,
			APIKey:  strings.TrimSpace(env.Vars[config.EnvGroqAPIKey]),
			KeyFunc: groqKeyFunc,
		}
	}
	if _, ok := shadowed[groq.OpenAIWhisperID]; !ok {
		deps.Whisper1 = &groq.Client{
			HTTP:           deps.HTTP,
			ID:             groq.OpenAIWhisperID,
			Name:           groq.OpenAIDisplayName,
			DefaultBaseURL: groq.OpenAIDefaultBaseURL,
			DefaultModel:   groq.OpenAIDefaultModel,
			MaxBytes:       groq.OpenAIMaxFileBytes,
			APIKey:         strings.TrimSpace(env.Vars[config.EnvOpenAIAPIKey]),
			KeyFunc:        openaiKeyFunc,
		}
	}
	if cfg != nil {
		var lookPath func(string) (string, error)
		if pathVar, ok := env.Vars["PATH"]; ok {
			lookPath = func(name string) (string, error) {
				return toolexec.LookPath(name, pathVar)
			}
		}
		for id, p := range cfg.ASRProviders {
			switch p.Type {
			case config.ASRTypeMistral:
				if deps.Mistral == nil {
					deps.Mistral = make(map[string]pipeline.Mistral)
				}
				key := strings.TrimSpace(env.Vars[config.ASRProviderKeyEnvVar(id)])
				if key == "" {
					key = strings.TrimSpace(env.Vars[config.EnvMistralAPIKey])
				}
				var keyFunc func(context.Context) (string, error)
				if s.services != nil {
					keyFunc = providerKeyWithFallbackFunc(s.services, id, "mistral")
				}
				deps.Mistral[id] = &mistral.Client{
					ID:      id,
					HTTP:    deps.HTTP,
					BaseURL: p.BaseURL,
					Model:   p.Model,
					APIKey:  key,
					KeyFunc: keyFunc,
				}
			case config.ASRTypeOpenAICompatible:
				if deps.OpenAICompat == nil {
					deps.OpenAICompat = make(map[string]pipeline.Groq)
				}
				key := strings.TrimSpace(env.Vars[config.ASRProviderKeyEnvVar(id)])
				if key == "" && id == groq.ID {
					key = strings.TrimSpace(env.Vars[config.EnvGroqAPIKey])
				}
				if key == "" && (id == "openai" || id == groq.OpenAIWhisperID) {
					key = strings.TrimSpace(env.Vars[config.EnvOpenAIAPIKey])
				}
				var keyFunc func(context.Context) (string, error)
				if s.services != nil {
					var fallbackID string
					if id == groq.OpenAIWhisperID {
						fallbackID = "openai"
					}
					keyFunc = providerKeyWithFallbackFunc(s.services, id, fallbackID)
				}
				baseURL := strings.TrimSpace(p.BaseURL)
				effectiveBase := baseURL
				if effectiveBase == "" {
					effectiveBase = groq.OpenAIDefaultBaseURL
				}
				var maxBytes int64
				if strings.TrimRight(effectiveBase, "/") == strings.TrimRight(groq.OpenAIDefaultBaseURL, "/") || id == groq.OpenAIWhisperID {
					maxBytes = groq.OpenAIMaxFileBytes
				}
				deps.OpenAICompat[id] = &groq.Client{
					HTTP:           deps.HTTP,
					ID:             id,
					Name:           openAICompatDisplayName(id),
					DefaultBaseURL: groq.OpenAIDefaultBaseURL,
					DefaultModel:   groq.OpenAIDefaultModel,
					MaxBytes:       maxBytes,
					BaseURL:        baseURL,
					Model:          strings.TrimSpace(p.Model),
					APIKey:         key,
					KeyFunc:        keyFunc,
				}
			case config.ASRTypeCommand:
				if deps.CommandASR == nil {
					deps.CommandASR = make(map[string]pipeline.CommandASR)
				}
				deps.CommandASR[id] = &cmdasr.Client{
					Provider: p,
					Runner:   deps.Runner,
					Env:      env.Vars,
					LookPath: lookPath,
				}
			}
		}
	}
	return nil
}

func openAICompatDisplayName(id string) string {
	switch id {
	case groq.ID:
		return "Groq"
	case groq.OpenAIWhisperID:
		return groq.OpenAIDisplayName
	default:
		return "ASR provider " + id
	}
}

func providerKeyFunc(svc interface {
	ProviderKey(context.Context, string) (string, bool, error)
}, id string) func(context.Context) (string, error) {
	return providerKeyWithFallbackFunc(svc, id, "")
}

func providerKeyWithFallbackFunc(svc interface {
	ProviderKey(context.Context, string) (string, bool, error)
}, id, fallbackID string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		k, ok, err := svc.ProviderKey(ctx, id)
		if err == nil && ok && k != "" {
			return k, nil
		}
		if errors.Is(err, secrets.ErrUnknownProvider) {
			err = nil
		}
		if fallbackID != "" && fallbackID != id {
			fk, fok, ferr := svc.ProviderKey(ctx, fallbackID)
			if ferr == nil && fok && fk != "" {
				return fk, nil
			}
			if ferr != nil && err == nil {
				err = ferr
			}
		}
		return "", err
	}
}
