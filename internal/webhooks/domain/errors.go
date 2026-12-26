package domain

import "errors"

// ErrInvalidArgument is returned when a webhook command is malformed.
var ErrInvalidArgument = errors.New("invalid argument")
