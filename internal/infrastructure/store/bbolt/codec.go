package store

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
)

func encode(v any) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("%w: 编码记录: %v", ErrCorrupt, err)
	}
	return data, nil
}

func decode(b []byte, v any) error {
	if len(b) == 0 {
		return fmt.Errorf("%w: 空值", ErrCorrupt)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	return nil
}

func putJSON(bucket interface {
	Put(key, value []byte) error
}, key string, v any) error {
	data, err := encode(v)
	if err != nil {
		return err
	}
	return bucket.Put([]byte(key), data)
}

func putJSONBytes(bucket interface {
	Put(key, value []byte) error
}, key []byte, v any) error {
	data, err := encode(v)
	if err != nil {
		return err
	}
	return bucket.Put(key, data)
}

func orderKey(position int) []byte {
	var key [8]byte
	binary.BigEndian.PutUint64(key[:], uint64(position))
	return key[:]
}

func historyKey(millis int64, seq uint64) []byte {
	var key [16]byte
	binary.BigEndian.PutUint64(key[0:8], uint64(millis))
	binary.BigEndian.PutUint64(key[8:16], seq)
	return key[:]
}
