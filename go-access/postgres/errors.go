package postgres

import "errors"

// ErrOtherItem refuses a relationship whose resource is not the item being
// applied, in [Change.Left] or in the updates a [State] returned. Nothing is
// written: the item's lock doesn't cover another item's relationships.
var ErrOtherItem = errors.New("postgres: relationship of another item")
