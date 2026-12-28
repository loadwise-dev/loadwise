// Port of lib/performance/types/db-model.ts.
package model

// IndexDirection is the sort direction of an index key.
type IndexDirection string

const (
	IndexDirectionAsc  IndexDirection = "asc"
	IndexDirectionDesc IndexDirection = "desc"
)

type IndexKey struct {
	Column     string
	Expression string
	Opclass    string
	// Direction is "" when undefined.
	Direction IndexDirection
	Semantics string
}
