package filesystemstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cache"
	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cachepurge/domain"
)

const receiptFile = "fleet-purge.json"

type purgeReceipt struct {
	ID       string `json:"id"`
	Hostname string `json:"hostname"`
	URI      string `json:"uri,omitempty"`
	Applied  bool   `json:"applied"`
}

func (s *Store) RecoverPurge(ctx context.Context) error {
	receipt, err := s.readPurgeReceipt()
	if err != nil || receipt.ID == "" || receipt.Applied {
		return err
	}
	return s.ApplyPurge(ctx, receipt.operation())
}

func (s *Store) PurgeReceipt() (domain.Operation, bool, error) {
	receipt, err := s.readPurgeReceipt()
	if err == nil && receipt.Applied {
		err = s.syncDirectory()
	}
	return receipt.operation(), receipt.Applied, err
}

func (s *Store) ClearPurgeReceipt() error {
	err := os.Remove(filepath.Join(s.directory, receiptFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove cache purge receipt: %w", err)
	}
	return s.syncDirectory()
}

func (s *Store) ApplyPurge(ctx context.Context, op domain.Operation) error {
	if !op.Valid() {
		return errors.New("invalid cache purge operation")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	receipt, err := s.readPurgeReceipt()
	if err != nil {
		return err
	}
	if receipt.ID != "" && receipt.operation() != op {
		return errors.New("a different cache purge is awaiting completion")
	}
	if receipt.Applied {
		return s.syncDirectory()
	}
	if receipt.ID == "" {
		receipt = purgeReceipt{ID: op.ID, Hostname: op.Hostname, URI: op.URI}
		if err := s.savePurgeReceipt(receipt); err != nil {
			return err
		}
	}
	if err := s.removePurgeMetadata(ctx, op); err != nil {
		return err
	}
	receipt.Applied = true
	return s.savePurgeReceipt(receipt)
}

func (s *Store) removePurgeMetadata(ctx context.Context, op domain.Operation) error {
	// Discover disk-only keys without holding the store lock. Cache hits can
	// continue during the scan while the application fences fill publication.
	keys := make(map[string]struct{})
	files, err := os.ReadDir(s.directory)
	if err != nil {
		return fmt.Errorf("read cache directory for purge: %w", err)
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if file.IsDir() || !isCacheMetadata(file.Name()) {
			continue
		}
		path := filepath.Join(s.directory, file.Name())
		data, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read cache metadata for purge: %w", err)
		}
		var item metadata
		if err := json.Unmarshal(data, &item); err != nil || path != s.metadataPath(item.Key) ||
			!cache.MatchesPurgeTarget(item.Key, op.Hostname, op.URI) {
			continue
		}
		keys[item.Key] = struct{}{}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// In-memory keys still identify their files if metadata was damaged on disk.
	for key := range s.knownKeys {
		if cache.MatchesPurgeTarget(key, op.Hostname, op.URI) {
			keys[key] = struct{}{}
		}
	}
	for key := range keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := removeMetadata(s.metadataPath(key)); err != nil {
			return err
		}
		s.cache.Del(key)
		delete(s.knownKeys, key)
	}
	s.cache.Wait()
	return s.syncDirectory()
}

func removeMetadata(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove cache metadata for purge: %w", err)
	}
	return nil
}

func (s *Store) readPurgeReceipt() (purgeReceipt, error) {
	data, err := os.ReadFile(filepath.Join(s.directory, receiptFile))
	if errors.Is(err, os.ErrNotExist) {
		return purgeReceipt{}, nil
	}
	if err != nil {
		return purgeReceipt{}, fmt.Errorf("read cache purge receipt: %w", err)
	}
	var receipt purgeReceipt
	if err := json.Unmarshal(data, &receipt); err != nil || !receipt.operation().Valid() {
		return purgeReceipt{}, errors.New("invalid cache purge receipt")
	}
	return receipt, nil
}

func (s *Store) savePurgeReceipt(receipt purgeReceipt) error {
	data, err := json.Marshal(receipt)
	if err != nil {
		return fmt.Errorf("encode cache purge receipt: %w", err)
	}
	if err := replaceFile(filepath.Join(s.directory, receiptFile), data, 0600, true); err != nil {
		return fmt.Errorf("write cache purge receipt: %w", err)
	}
	return s.syncDirectory()
}

func (s *Store) syncDirectory() error {
	dir, err := os.Open(s.directory)
	if err != nil {
		return fmt.Errorf("open cache directory for sync: %w", err)
	}
	syncErr := dir.Sync()
	if err := errors.Join(syncErr, dir.Close()); err != nil {
		return fmt.Errorf("sync cache directory: %w", err)
	}
	return nil
}

func (r purgeReceipt) operation() domain.Operation {
	return domain.Operation{ID: r.ID, Hostname: r.Hostname, URI: r.URI}
}
