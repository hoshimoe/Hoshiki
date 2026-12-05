package moduledata

// Snapshot is a private portable data projection. Native database backups also
// retain mutation receipts; portable content imports do not replay old receipts.
// Events is the complete journal of Definition.ID, with EventSequence equal to
// its last sequence (zero for an empty journal). Import never emits new events.
type Snapshot struct {
	Definition    Definition     `json:"definition"`
	Records       []StoredRecord `json:"records"`
	Events        []Event        `json:"events,omitempty"`
	EventSequence int64          `json:"event_sequence,omitempty"`
}

type StoredRecord struct {
	Collection string `json:"collection"`
	Record     Record `json:"record"`
	Deleted    bool   `json:"deleted,omitempty"`
}
