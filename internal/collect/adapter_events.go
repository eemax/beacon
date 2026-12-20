package collect

import (
	"errors"
	"time"

	"github.com/eemax/beacon/internal/logbook"
	"github.com/eemax/beacon/internal/spec"
	"github.com/eemax/beacon/internal/statefile"
)

// Only these pairs go in the log. In particular a diagnostic, even a masked one,
// is never a title, detail or deduplication key.
type adapterKind struct{ failure, recovery string }

var (
	definitionAdapter = adapterKind{"definition_invalid", "definition_recovered"}
	stateReport       = adapterKind{"state_adapter_failed", "state_adapter_recovered"}
	runReport         = adapterKind{"run_adapter_failed", "run_adapter_recovered"}
	adapterTitles     = map[string]string{
		"definition_invalid":      "Definition invalid",
		"definition_recovered":    "Definition recovered",
		"state_adapter_failed":    "State adapter failed",
		"state_adapter_recovered": "State adapter recovered",
		"run_adapter_failed":      "Run adapter failed",
		"run_adapter_recovered":   "Run adapter recovered",
	}
)

func (a adapterKind) key(id string) string { return a.failure + ":" + id }

func (a adapterKind) forget(s *statefile.State, id string) {
	delete(s.AdapterFailures, a.key(id))
	delete(s.AdapterNotes, a.key(id))
}

// observe runs under the state lock. Keep the transition and its stable event id
// together until the log accepts it, even if the next observation is a recovery.
func (a adapterKind) observe(s *statefile.State, id string, failed bool, at time.Time) {
	key := a.key(id)
	if s.AdapterFailures[key] == failed {
		return
	}
	eventID := NewID()
	code := a.recovery
	if failed {
		if s.AdapterFailures == nil {
			s.AdapterFailures = map[string]bool{}
		}
		s.AdapterFailures[key] = true
		if a != runReport {
			if s.AdapterNotes == nil {
				s.AdapterNotes = map[string]statefile.AdapterNote{}
			}
			s.AdapterNotes[key] = statefile.AdapterNote{ID: eventID}
		}
		code = a.failure
	} else {
		a.forget(s, id)
	}
	s.AdapterPending = append(s.AdapterPending, statefile.AdapterEdge{ID: eventID, Component: id, Code: code, At: at})
}

// flushAdapters is called in a subsequent state update. A crash after Append
// but before saving state replays the same ids, not new copies of the events.
func flushAdapters(s *statefile.State, log logbook.Log) error {
	if len(s.AdapterPending) == 0 {
		return nil
	}
	events := make([]*spec.Event, 0, len(s.AdapterPending))
	for _, edge := range s.AdapterPending {
		title, ok := adapterTitles[edge.Code]
		if !ok {
			return errors.New("invalid pending adapter code")
		}
		events = append(events, &spec.Event{Type: "event", Kind: "note", ID: edge.ID, At: edge.At,
			Component: edge.Component, Title: title, Detail: edge.Code})
	}
	if err := log.AppendEventsOnce(events); err != nil {
		return err
	}
	for _, e := range events {
		key := e.Detail + ":" + e.Component
		if note, ok := s.AdapterNotes[key]; ok && note.ID == e.ID {
			note.Seq = e.Seq
			s.AdapterNotes[key] = note
		}
	}
	s.AdapterPending = nil
	return nil
}
