package filler

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/loomarr/loomarr/internal/api/httpcore"
	"github.com/loomarr/loomarr/internal/filler/enrichment"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/taxonomy"
)

// Grounding an operator's clip edit before it is written. The single-clip PATCH and the bulk bar
// ground tags here and both write through records.ApplyOperatorClipEdit (§10 V45a).

// groundOperatorTags grounds an operator's tag set against the LIVE taxonomy. An unknown slug 422s
// before the edit writes anything — never silently persisted, never silently dropped.
func (s *Handlers) groundOperatorTags(ctx context.Context, raw []string) ([]string, *taxonomy.Forest, error) {
	taxa, err := s.store.ListTaxa(ctx)
	if err != nil {
		return nil, nil, err
	}
	forest := taxonomy.New(taxa)
	leaves, unknown, ok := forest.Ground(raw)
	if !ok {
		return nil, nil, httpcore.Unprocessable("Unknown tag",
			fmt.Sprintf("The tag %q is not in the classification vocabulary. Add it under Filler → Advanced → Classification vocabulary first, or choose an existing tag.", unknown))
	}
	return leaves, forest, nil
}

// resolveOperatorGeography turns an operator's geography edit into the grounded value to store,
// refusing it before the edit writes anything. Every station resolves against the directory
// (#2059 decision 5): a local clip airs near it, and a national one keeps it as provenance.
func (s *Handlers) resolveOperatorGeography(ctx context.Context, g ClipGeographyDTO) (enrichment.Geography, error) {
	scope := pod.GeographicScope(g.Scope)
	geo := pod.Geography{Country: g.Country}.Normalize()
	if err := geo.Validate(); err != nil {
		return enrichment.Geography{}, httpcore.Unprocessable("Invalid geography", err.Error())
	}
	airDate := strings.TrimSpace(g.AirDate)
	if airDate != "" {
		if _, err := time.Parse(time.DateOnly, airDate); err != nil {
			return enrichment.Geography{}, httpcore.Unprocessable("Invalid air date", "Air date must use YYYY-MM-DD.")
		}
	}
	station := ""
	if typed := strings.TrimSpace(g.Station); typed != "" && scope != pod.GeographicUnknown {
		dir, err := s.stationDirectory(ctx)
		if err != nil {
			return enrichment.Geography{}, huma.Error500InternalServerError("load broadcast stations", err)
		}
		found, ok := dir.Resolve(typed, airDate)
		if !ok {
			return enrichment.Geography{}, httpcore.Unprocessable("Unknown station", "That call sign doesn't match exactly one TV station on that air date. Check the call sign and date.")
		}
		if geo.Country != "" && geo.Country != found.Country {
			return enrichment.Geography{}, httpcore.Unprocessable("Invalid geography", "That station is in "+found.Country+", not "+geo.Country+".")
		}
		station, geo.Country = found.ID, found.Country
	}
	switch scope {
	case pod.GeographicUnknown:
		geo = pod.Geography{}
	case pod.GeographicNational:
		if geo.Country == "" {
			return enrichment.Geography{}, httpcore.Unprocessable("Invalid geography", "National clips require a country.")
		}
	case pod.GeographicLocal:
		if station == "" {
			return enrichment.Geography{}, httpcore.Unprocessable("Invalid geography", "Local clips require the broadcast station they belong to.")
		}
	default:
		return enrichment.Geography{}, httpcore.Unprocessable("Invalid geography", "Geographic scope must be unknown, national, or local.")
	}
	return enrichment.Geography{
		Scope: string(scope), Country: geo.Country, Network: strings.TrimSpace(g.Network), Station: station, AirDate: airDate,
	}, nil
}
