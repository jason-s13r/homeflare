// Package telemetry receives celld's OpenTelemetry export (OTLP/HTTP protobuf),
// keeps recent logs per app on disk, and streams them live to `wrangler tail`
// and the Dashboard.
//
// celld can only send to one place: CELLD_OTEL is either the bucket (Parquet)
// or one collector URL. Homeflare points it at the platform.
package telemetry

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
)

// Span is the part of an OTLP span Homeflare uses.
type Span struct {
	TraceID, SpanID, ParentSpanID string
	Name                          string
	Kind                          int
	Start, End                    uint64 // unix nanoseconds
	Attrs                         map[string]string
	StatusCode                    int // 0 unset, 1 ok, 2 error
	StatusMessage                 string
	Events                        []SpanEvent
	Service                       string
}

// SpanEvent is an OTLP span event, such as an exception.
type SpanEvent struct {
	Time  uint64
	Name  string
	Attrs map[string]string
}

// LogRecord is the part of an OTLP log record Homeflare uses.
type LogRecord struct {
	Time           uint64 // unix nanoseconds
	SeverityNumber int
	SeverityText   string
	Body           string
	TraceID        string
	SpanID         string
	Attrs          map[string]string
	Service        string
}

// The protobuf wire format, enough of it to read OTLP.

type field struct {
	num    int
	wire   int
	varint uint64
	bytes  []byte
}

var errTruncated = errors.New("otlp: truncated message")

func fields(b []byte, fn func(f field) error) error {
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return errTruncated
		}
		b = b[n:]
		f := field{num: int(key >> 3), wire: int(key & 7)}
		switch f.wire {
		case 0:
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return errTruncated
			}
			f.varint, b = v, b[n:]
		case 1:
			if len(b) < 8 {
				return errTruncated
			}
			f.varint, b = binary.LittleEndian.Uint64(b), b[8:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return errTruncated
			}
			f.bytes, b = b[n:n+int(l)], b[n+int(l):]
		case 5:
			if len(b) < 4 {
				return errTruncated
			}
			f.varint, b = uint64(binary.LittleEndian.Uint32(b)), b[4:]
		default:
			return fmt.Errorf("otlp: unsupported wire type %d", f.wire)
		}
		if err := fn(f); err != nil {
			return err
		}
	}
	return nil
}

// anyValue renders an OTLP AnyValue as text.
func anyValue(b []byte) (string, error) {
	var out string
	err := fields(b, func(f field) error {
		switch f.num {
		case 1: // string
			out = string(f.bytes)
		case 2: // bool
			out = strconv.FormatBool(f.varint != 0)
		case 3: // int
			out = strconv.FormatInt(int64(f.varint), 10)
		case 4: // double
			out = strconv.FormatFloat(math.Float64frombits(f.varint), 'g', -1, 64)
		case 5, 6: // array, kvlist
			out = "[" + strconv.Itoa(len(f.bytes)) + " bytes]"
		case 7: // bytes
			out = hex.EncodeToString(f.bytes)
		}
		return nil
	})
	return out, err
}

// keyValue reads an OTLP KeyValue into m.
func keyValue(b []byte, m map[string]string) error {
	var k, v string
	err := fields(b, func(f field) error {
		var err error
		switch f.num {
		case 1:
			k = string(f.bytes)
		case 2:
			v, err = anyValue(f.bytes)
		}
		return err
	})
	if err == nil && k != "" {
		m[k] = v
	}
	return err
}

// resourceService reads service.name from an OTLP Resource.
func resourceService(b []byte) (string, error) {
	attrs := map[string]string{}
	err := fields(b, func(f field) error {
		if f.num == 1 {
			return keyValue(f.bytes, attrs)
		}
		return nil
	})
	return attrs["service.name"], err
}

// DecodeLogs reads an ExportLogsServiceRequest.
func DecodeLogs(b []byte) ([]LogRecord, error) {
	var out []LogRecord
	err := fields(b, func(rl field) error { // resource_logs
		if rl.num != 1 {
			return nil
		}
		var service string
		var records []LogRecord
		err := fields(rl.bytes, func(f field) error {
			switch f.num {
			case 1: // resource
				s, err := resourceService(f.bytes)
				service = s
				return err
			case 2: // scope_logs
				return fields(f.bytes, func(sl field) error {
					if sl.num != 2 {
						return nil
					}
					r, err := decodeLogRecord(sl.bytes)
					records = append(records, r)
					return err
				})
			}
			return nil
		})
		for i := range records {
			records[i].Service = service
		}
		out = append(out, records...)
		return err
	})
	return out, err
}

func decodeLogRecord(b []byte) (LogRecord, error) {
	r := LogRecord{Attrs: map[string]string{}}
	var observed uint64
	err := fields(b, func(f field) error {
		var err error
		switch f.num {
		case 1:
			r.Time = f.varint
		case 11:
			observed = f.varint
		case 2:
			r.SeverityNumber = int(f.varint)
		case 3:
			r.SeverityText = string(f.bytes)
		case 5:
			r.Body, err = anyValue(f.bytes)
		case 6:
			err = keyValue(f.bytes, r.Attrs)
		case 9:
			r.TraceID = hex.EncodeToString(f.bytes)
		case 10:
			r.SpanID = hex.EncodeToString(f.bytes)
		}
		return err
	})
	if r.Time == 0 {
		r.Time = observed
	}
	return r, err
}

// DecodeTraces reads an ExportTraceServiceRequest.
func DecodeTraces(b []byte) ([]Span, error) {
	var out []Span
	err := fields(b, func(rs field) error { // resource_spans
		if rs.num != 1 {
			return nil
		}
		var service string
		var spans []Span
		err := fields(rs.bytes, func(f field) error {
			switch f.num {
			case 1:
				s, err := resourceService(f.bytes)
				service = s
				return err
			case 2: // scope_spans
				return fields(f.bytes, func(ss field) error {
					if ss.num != 2 {
						return nil
					}
					s, err := decodeSpan(ss.bytes)
					spans = append(spans, s)
					return err
				})
			}
			return nil
		})
		for i := range spans {
			spans[i].Service = service
		}
		out = append(out, spans...)
		return err
	})
	return out, err
}

func decodeSpan(b []byte) (Span, error) {
	s := Span{Attrs: map[string]string{}}
	err := fields(b, func(f field) error {
		switch f.num {
		case 1:
			s.TraceID = hex.EncodeToString(f.bytes)
		case 2:
			s.SpanID = hex.EncodeToString(f.bytes)
		case 4:
			s.ParentSpanID = hex.EncodeToString(f.bytes)
		case 5:
			s.Name = string(f.bytes)
		case 6:
			s.Kind = int(f.varint)
		case 7:
			s.Start = f.varint
		case 8:
			s.End = f.varint
		case 9:
			return keyValue(f.bytes, s.Attrs)
		case 11: // events
			ev := SpanEvent{Attrs: map[string]string{}}
			err := fields(f.bytes, func(e field) error {
				switch e.num {
				case 1:
					ev.Time = e.varint
				case 2:
					ev.Name = string(e.bytes)
				case 3:
					return keyValue(e.bytes, ev.Attrs)
				}
				return nil
			})
			s.Events = append(s.Events, ev)
			return err
		case 15: // status
			return fields(f.bytes, func(st field) error {
				switch st.num {
				case 2:
					s.StatusMessage = string(st.bytes)
				case 3:
					s.StatusCode = int(st.varint)
				}
				return nil
			})
		}
		return nil
	})
	return s, err
}
