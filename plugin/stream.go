package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
)

// errAfterClaim ends a stream whose provider yielded something after its complete claim.
var errAfterClaim = errors.New("the provider yielded a record after its complete claim")

// errUnknownRecord ends a stream whose provider yielded a record of a type that the
// contract does not have. A type outside this package can satisfy Record by embedding
// one of the contract's records.
var errUnknownRecord = errors.New("the provider yielded a record of a type the contract does not have")

// errNoRecord ends a stream whose provider yielded neither a record nor an error.
var errNoRecord = errors.New("the provider yielded a nil record with no error")

// forward reads a provider's stream and hands each resource and quota to emit, as a
// value and with its encoding. It applies the rules that hold on every transport: the
// stream stops at its first error, a record whose encoding is longer than MaxRecordBytes
// ends it with ErrRecordTooLarge, and the complete claim counts only when nothing
// follows it. An error from emit ends the stream too.
//
// It returns the error that ended the stream, and otherwise whether the provider made
// the complete claim.
func forward(records iter.Seq2[Record, error], emit func(record Record, encoded []byte) error) (complete bool, err error) {
	for record, err := range records {
		if err != nil {
			return false, err
		}
		if complete {
			return false, errAfterClaim
		}
		value, err := asValue(record)
		if err != nil {
			return false, err
		}
		if _, isClaim := value.(Complete); isClaim {
			complete = true
			continue
		}
		encoded, err := encode(value)
		if err != nil {
			return false, err
		}
		if err := emit(value, encoded); err != nil {
			return false, err
		}
	}
	return complete, nil
}

// asValue returns the record that a provider yielded as a value: a provider may yield a
// pointer to a record as well. It refuses a nil record, and a record of any type but
// Complete, Resource and Quota.
func asValue(record Record) (Record, error) {
	switch typed := record.(type) {
	case nil:
		return nil, errNoRecord
	case *Complete:
		if typed == nil {
			return nil, errNoRecord
		}
		return *typed, nil
	case *Resource:
		if typed == nil {
			return nil, errNoRecord
		}
		return *typed, nil
	case *Quota:
		if typed == nil {
			return nil, errNoRecord
		}
		return *typed, nil
	case Complete, Resource, Quota:
		return record, nil
	default:
		return nil, fmt.Errorf("%w: %T", errUnknownRecord, record)
	}
}

// encode returns the JSON encoding of a record, whose length is the record's size on
// every transport. It leaves <, > and & as they are, which encoding/json would escape
// by default. It refuses a record over the cap on that size.
func encode(record Record) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(record); err != nil {
		return nil, fmt.Errorf("encode a record: %w", err)
	}
	encoded := bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))
	if len(encoded) > MaxRecordBytes {
		return nil, fmt.Errorf("%w: %d bytes, and the cap is %d", ErrRecordTooLarge, len(encoded), MaxRecordBytes)
	}
	return encoded, nil
}

// decode returns the record that an encoding holds. The result shares no memory with
// the record the encoding was made from.
func decode[T Record](encoded []byte) (Record, error) {
	var record T
	if err := json.Unmarshal(encoded, &record); err != nil {
		return nil, fmt.Errorf("decode a record: %w", err)
	}
	return record, nil
}
