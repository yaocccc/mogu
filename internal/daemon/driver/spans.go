package driver

import "context"

// SpanReader reads several intervals of one native resource at one version.
// Results preserve request order. A corrupt interval must never be replaced
// by the current tail. History remains distinct from rich presentation data.
type SpanReader interface {
	ReadSpans(context.Context, NativeKey, []Span) ([]History, error)
}

// ReadSpans uses the batched capability when available. A legacy reader can
// read individual fixed boundaries; the caller still gets all or no results.
func ReadSpans(ctx context.Context, r HistoryReader, k NativeKey, spans []Span) ([]History, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(spans) == 0 {
		return nil, nil
	}
	for _, s := range spans {
		if s.Fingerprint != "" && s.Through == "" {
			return nil, ErrHistory
		}
	}
	var out []History
	if b, ok := r.(SpanReader); ok {
		var err error
		out, err = b.ReadSpans(ctx, k, spans)
		if err != nil {
			return nil, err
		}
	} else {
		for _, s := range spans {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			h, e := r.ReadHistory(ctx, k, s)
			if e != nil {
				return nil, e
			}
			out = append(out, h)
		}
	}
	if len(out) != len(spans) {
		return nil, ErrHistory
	}
	for i, s := range spans {
		h := out[i]
		if h.Fingerprint == "" || s.Through != "" && s.Through != h.Through || s.Fingerprint != "" && s.Fingerprint != h.Fingerprint {
			return nil, ErrHistory
		}
	}
	return out, nil
}
