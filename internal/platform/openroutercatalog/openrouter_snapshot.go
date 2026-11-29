package openroutercatalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/platform/httpx"
	"github.com/loomarr/loomarr/internal/platform/openroutermedia"
)

const (
	OpenRouterSnapshotSchemaVersion = 3
	maxSnapshotModels               = 16
	maxSnapshotEndpoints            = 256
	maxSnapshotPricingOverrides     = 4
	maxSnapshotResponseBytes        = 8 << 20
	maxSnapshotTotalBytes           = 32 << 20
	maxSnapshotAge                  = 24 * time.Hour
	maxFieldBytes                   = 512
)

type OpenRouterSnapshotConfig struct {
	BaseURL              string
	APIKey               string
	Models               []string
	OutputModality       string
	RetrievedAt          time.Time
	Client               *http.Client
	AllowInsecureTestURL bool
}

type openRouterEndpointsResponse struct {
	Data struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Created      int64  `json:"created"`
		Architecture struct {
			InputModalities  []string `json:"input_modalities"`
			OutputModalities []string `json:"output_modalities"`
		} `json:"architecture"`
		Endpoints []openRouterEndpointWire `json:"endpoints"`
	} `json:"data"`
}

type openRouterModelsResponse struct {
	Data []struct {
		ID            string `json:"id"`
		CanonicalSlug string `json:"canonical_slug"`
		Name          string `json:"name"`
		Created       int64  `json:"created"`
	} `json:"data"`
}

type openRouterZDRResponse struct {
	Data []openRouterEndpointWire `json:"data"`
}

type openRouterEndpointWire struct {
	Name                    string                     `json:"name"`
	ModelID                 string                     `json:"model_id"`
	ProviderName            string                     `json:"provider_name"`
	Tag                     string                     `json:"tag"`
	Quantization            string                     `json:"quantization"`
	ContextLength           int64                      `json:"context_length"`
	MaxCompletionTokens     int64                      `json:"max_completion_tokens"`
	MaxPromptTokens         int64                      `json:"max_prompt_tokens"`
	SupportedParameters     []string                   `json:"supported_parameters"`
	Pricing                 map[string]json.RawMessage `json:"pricing"`
	Status                  int                        `json:"status"`
	SupportsImplicitCaching bool                       `json:"supports_implicit_caching"`
}

// FetchOpenRouterSnapshot performs one bounded model-catalog request, one
// bounded ZDR-list request, and one bounded endpoint request per requested
// model. It performs no inference.
func FetchOpenRouterSnapshot(ctx context.Context, config OpenRouterSnapshotConfig) (openroutermedia.CapabilitySnapshot, error) {
	baseURL, client, err := openRouterMetadataTransport(config)
	if err != nil {
		return openroutermedia.CapabilitySnapshot{}, err
	}
	models, err := validateSnapshotModels(config.Models)
	if err != nil {
		return openroutermedia.CapabilitySnapshot{}, err
	}
	if config.RetrievedAt.IsZero() {
		return openroutermedia.CapabilitySnapshot{}, fmt.Errorf("OpenRouter snapshot requires an explicit retrieval time")
	}
	snapshot := openroutermedia.CapabilitySnapshot{SchemaVersion: OpenRouterSnapshotSchemaVersion, SourceBaseURL: baseURL, RetrievedAt: config.RetrievedAt.UTC()}
	var totalBytes int64
	var catalog openRouterModelsResponse
	catalogURL := baseURL + "/models"
	if config.OutputModality != "" {
		if !validOpenRouterCatalogModality(config.OutputModality) {
			return openroutermedia.CapabilitySnapshot{}, fmt.Errorf("OpenRouter snapshot output modality %q is invalid", config.OutputModality)
		}
		query := url.Values{"output_modalities": []string{config.OutputModality}}
		catalogURL += "?" + query.Encode()
	}
	read, err := getOpenRouterJSON(ctx, client, catalogURL, config.APIKey, &catalog)
	if err != nil {
		return openroutermedia.CapabilitySnapshot{}, fmt.Errorf("fetch OpenRouter model catalog: %w", err)
	}
	snapshot.Requests++
	totalBytes += read
	catalogModels := make(map[string]struct {
		canonicalSlug string
		name          string
		created       int64
	}, len(catalog.Data))
	for _, model := range catalog.Data {
		if _, duplicate := catalogModels[model.ID]; duplicate {
			return openroutermedia.CapabilitySnapshot{}, fmt.Errorf("OpenRouter model catalog repeats %q", model.ID)
		}
		catalogModels[model.ID] = struct {
			canonicalSlug string
			name          string
			created       int64
		}{model.CanonicalSlug, model.Name, model.Created}
	}
	var zdr openRouterZDRResponse
	read, err = getOpenRouterJSON(ctx, client, baseURL+"/endpoints/zdr", config.APIKey, &zdr)
	if err != nil {
		return openroutermedia.CapabilitySnapshot{}, fmt.Errorf("fetch OpenRouter ZDR endpoints: %w", err)
	}
	snapshot.Requests++
	totalBytes += read
	zdrKeys := make(map[string]struct{}, len(zdr.Data))
	for _, endpoint := range zdr.Data {
		zdrKeys[openRouterEndpointKey(endpoint)] = struct{}{}
	}
	for _, modelID := range models {
		catalogModel, ok := catalogModels[modelID]
		if !ok || catalogModel.canonicalSlug == "" {
			return openroutermedia.CapabilitySnapshot{}, fmt.Errorf("OpenRouter model catalog omitted canonical identity for %q", modelID)
		}
		var response openRouterEndpointsResponse
		modelPath := strings.Join([]string{url.PathEscape(strings.Split(modelID, "/")[0]), url.PathEscape(strings.Split(modelID, "/")[1])}, "/")
		read, err := getOpenRouterJSON(ctx, client, baseURL+"/models/"+modelPath+"/endpoints", config.APIKey, &response)
		if err != nil {
			return openroutermedia.CapabilitySnapshot{}, fmt.Errorf("fetch OpenRouter model %q endpoints: %w", modelID, err)
		}
		snapshot.Requests++
		if totalBytes > maxSnapshotTotalBytes-read {
			return openroutermedia.CapabilitySnapshot{}, fmt.Errorf("OpenRouter snapshot responses exceed %d-byte total ceiling", maxSnapshotTotalBytes)
		}
		totalBytes += read
		if response.Data.ID != modelID || response.Data.Name != catalogModel.name || response.Data.Created != catalogModel.created {
			return openroutermedia.CapabilitySnapshot{}, fmt.Errorf("OpenRouter endpoint response for %q returned model %q", modelID, response.Data.ID)
		}
		model := openroutermedia.CapabilityModelSnapshot{
			ID: modelID, CanonicalSlug: catalogModel.canonicalSlug, Name: response.Data.Name, Created: response.Data.Created,
			InputModalities:  sortedUnique(response.Data.Architecture.InputModalities),
			OutputModalities: sortedUnique(response.Data.Architecture.OutputModalities),
		}
		if len(response.Data.Endpoints) == 0 || len(response.Data.Endpoints) > maxSnapshotEndpoints {
			return openroutermedia.CapabilitySnapshot{}, fmt.Errorf("OpenRouter model %q returned an invalid endpoint count", modelID)
		}
		for _, wire := range response.Data.Endpoints {
			pricing, pricingOverrides, err := normalizeOpenRouterEndpointPricing(wire.Pricing)
			if err != nil {
				return openroutermedia.CapabilitySnapshot{}, fmt.Errorf("OpenRouter model %q endpoint %q pricing: %w", modelID, wire.Tag, err)
			}
			_, isZDR := zdrKeys[openRouterEndpointKey(wire)]
			model.Endpoints = append(model.Endpoints, openroutermedia.CapabilityEndpointSnapshot{
				Name: wire.Name, ModelID: wire.ModelID, ProviderName: wire.ProviderName, ProviderSlug: wire.Tag,
				Quantization: wire.Quantization, ContextLength: wire.ContextLength,
				MaxCompletionTokens: wire.MaxCompletionTokens, MaxPromptTokens: wire.MaxPromptTokens,
				SupportedParameters: sortedUnique(wire.SupportedParameters), Pricing: pricing, PricingOverrides: pricingOverrides,
				Status: wire.Status, ZDR: isZDR, SupportsImplicitCache: wire.SupportsImplicitCaching,
			})
		}
		slices.SortFunc(model.Endpoints, func(a, b openroutermedia.CapabilityEndpointSnapshot) int {
			if n := strings.Compare(a.ProviderSlug, b.ProviderSlug); n != 0 {
				return n
			}
			return strings.Compare(a.Name, b.Name)
		})
		snapshot.Models = append(snapshot.Models, model)
	}
	snapshot.ResponseBytes = totalBytes
	if err := ValidateOpenRouterSnapshot(snapshot); err != nil {
		return openroutermedia.CapabilitySnapshot{}, err
	}
	return snapshot, nil
}

func validOpenRouterCatalogModality(value string) bool {
	if value == "" || len(value) > 32 {
		return false
	}
	for _, r := range value {
		if (r < 'a' || r > 'z') && r != '_' {
			return false
		}
	}
	return true
}

func openRouterMetadataTransport(config OpenRouterSnapshotConfig) (string, *http.Client, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	if baseURL == "" {
		baseURL = OpenRouterBaseURL
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", nil, fmt.Errorf("OpenRouter snapshot requires an HTTP API base")
	}
	loopbackTest := config.AllowInsecureTestURL && loopbackHost(parsed.Hostname())
	if !loopbackTest && (parsed.Scheme != "https" || !strings.EqualFold(parsed.Hostname(), "openrouter.ai") || parsed.Path != "/api/v1") {
		return "", nil, fmt.Errorf("OpenRouter snapshot requires the canonical HTTPS API base outside a loopback test server")
	}
	if strings.TrimSpace(config.APIKey) == "" {
		return "", nil, fmt.Errorf("OpenRouter snapshot requires an API key for the ZDR endpoint list")
	}
	client := config.Client
	if client == nil {
		client = httpx.NewNamed(httpx.TargetFillerOpenRouterSnapshot, httpx.TimeoutLLM)
	}
	copy := *client
	copy.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	return baseURL, &copy, nil
}

func validateSnapshotModels(models []string) ([]string, error) {
	if len(models) == 0 || len(models) > maxSnapshotModels {
		return nil, fmt.Errorf("OpenRouter snapshot requires between one and %d models", maxSnapshotModels)
	}
	result := append([]string(nil), models...)
	for _, model := range result {
		parts := strings.Split(model, "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" || strings.Contains(strings.ToLower(model), "latest") || len(model) > maxFieldBytes {
			return nil, fmt.Errorf("OpenRouter snapshot model %q is not one concrete namespaced ID", model)
		}
	}
	slices.Sort(result)
	if len(sortedUnique(result)) != len(result) {
		return nil, fmt.Errorf("OpenRouter snapshot model IDs must be unique")
	}
	return result, nil
}

func getOpenRouterJSON(ctx context.Context, client *http.Client, endpoint, apiKey string, target any) (int64, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+apiKey)
	request.Header.Set("HTTP-Referer", "https://github.com/loomarr/loomarr")
	request.Header.Set("X-OpenRouter-Title", "Loomarr filler certification")
	response, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxSnapshotResponseBytes+1))
	if err != nil {
		return 0, err
	}
	if len(raw) > maxSnapshotResponseBytes {
		return 0, fmt.Errorf("response exceeded %d-byte ceiling", maxSnapshotResponseBytes)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return int64(len(raw)), fmt.Errorf("status %d: %s", response.StatusCode, boundedMessage(raw))
	}
	if err := decodeProviderJSON(raw, target); err != nil {
		return int64(len(raw)), err
	}
	return int64(len(raw)), nil
}

func openRouterEndpointKey(endpoint openRouterEndpointWire) string {
	return endpoint.ModelID + "\x00" + endpoint.Tag + "\x00" + endpoint.ProviderName + "\x00" + endpoint.Name
}

func normalizeOpenRouterPricing(raw map[string]json.RawMessage) (map[string]string, error) {
	pricing := make(map[string]string, len(raw))
	for name, value := range raw {
		if name == "overrides" {
			continue
		}
		if len(name) > maxFieldBytes {
			return nil, fmt.Errorf("price key is too long")
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			continue
		}
		var text string
		if err := json.Unmarshal(value, &text); err == nil {
			pricing[name] = text
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader(value))
		decoder.UseNumber()
		var number json.Number
		if err := decoder.Decode(&number); err != nil {
			return nil, fmt.Errorf("price %q is not exact numeric text", name)
		}
		pricing[name] = number.String()
	}
	return pricing, nil
}

func normalizeOpenRouterEndpointPricing(raw map[string]json.RawMessage) (map[string]string, []openroutermedia.PricingOverride, error) {
	pricing, err := normalizeOpenRouterPricing(raw)
	if err != nil {
		return nil, nil, err
	}
	rawOverrides, ok := raw["overrides"]
	if !ok || bytes.Equal(bytes.TrimSpace(rawOverrides), []byte("null")) {
		return pricing, nil, nil
	}
	var wireOverrides []map[string]json.RawMessage
	if err := json.Unmarshal(rawOverrides, &wireOverrides); err != nil {
		return nil, nil, fmt.Errorf("price overrides are not an array: %w", err)
	}
	if len(wireOverrides) == 0 || len(wireOverrides) > maxSnapshotPricingOverrides {
		return nil, nil, fmt.Errorf("price overrides require between one and %d tiers", maxSnapshotPricingOverrides)
	}
	overrides := make([]openroutermedia.PricingOverride, 0, len(wireOverrides))
	for _, wire := range wireOverrides {
		rawThreshold, ok := wire["min_prompt_tokens"]
		if !ok {
			return nil, nil, fmt.Errorf("price override lacks min_prompt_tokens")
		}
		delete(wire, "min_prompt_tokens")
		var threshold json.Number
		decoder := json.NewDecoder(bytes.NewReader(rawThreshold))
		decoder.UseNumber()
		if err := decoder.Decode(&threshold); err != nil {
			return nil, nil, fmt.Errorf("price override min_prompt_tokens is not an exact integer")
		}
		minimumPromptTokens, err := threshold.Int64()
		if err != nil || minimumPromptTokens <= 0 {
			return nil, nil, fmt.Errorf("price override min_prompt_tokens must be a positive integer")
		}
		tierPricing, err := normalizeOpenRouterPricing(wire)
		if err != nil {
			return nil, nil, fmt.Errorf("price override at %d prompt tokens: %w", minimumPromptTokens, err)
		}
		if len(tierPricing) == 0 {
			return nil, nil, fmt.Errorf("price override at %d prompt tokens is empty", minimumPromptTokens)
		}
		overrides = append(overrides, openroutermedia.PricingOverride{MinimumPromptTokens: minimumPromptTokens, Pricing: tierPricing})
	}
	slices.SortFunc(overrides, func(left, right openroutermedia.PricingOverride) int {
		switch {
		case left.MinimumPromptTokens < right.MinimumPromptTokens:
			return -1
		case left.MinimumPromptTokens > right.MinimumPromptTokens:
			return 1
		default:
			return 0
		}
	})
	for index := 1; index < len(overrides); index++ {
		if overrides[index-1].MinimumPromptTokens == overrides[index].MinimumPromptTokens {
			return nil, nil, fmt.Errorf("price overrides repeat min_prompt_tokens %d", overrides[index].MinimumPromptTokens)
		}
	}
	return pricing, overrides, nil
}

func sortedUnique(values []string) []string {
	result := append([]string(nil), values...)
	slices.Sort(result)
	return slices.Compact(result)
}

func OpenRouterSnapshotSHA256(snapshot openroutermedia.CapabilitySnapshot) string {
	data, err := json.Marshal(snapshot)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func ValidateOpenRouterSnapshot(snapshot openroutermedia.CapabilitySnapshot) error {
	return openroutermedia.ValidateCapabilitySnapshot(snapshot)
}

func snapshotModel(snapshot openroutermedia.CapabilitySnapshot, id string) (openroutermedia.CapabilityModelSnapshot, bool) {
	for _, model := range snapshot.Models {
		if model.ID == id {
			return model, true
		}
	}
	return openroutermedia.CapabilityModelSnapshot{}, false
}

func snapshotEndpoint(model openroutermedia.CapabilityModelSnapshot, slug, provider string) (openroutermedia.CapabilityEndpointSnapshot, bool) {
	for _, endpoint := range model.Endpoints {
		if endpoint.ProviderSlug == slug && endpoint.ProviderName == provider {
			return endpoint, true
		}
	}
	return openroutermedia.CapabilityEndpointSnapshot{}, false
}
