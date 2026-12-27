package image

import (
	"errors"
	"slices"
	"testing"
)

type referenceBlob struct {
	mediaBlobStub
	loaded []string
}

func (blob *referenceBlob) Load(key string) ([]byte, error) {
	blob.loaded = append(blob.loaded, key)
	return blob.mediaBlobStub.Load(key)
}

// TestPrepareReferencesPreflightsOnlyNewKeys 验证只读新增文件，保留和移除的图片不依赖文件可用性。
func TestPrepareReferencesPreflightsOnlyNewKeys(t *testing.T) {
	const (
		retained = "11111111111111111111111111111111.jpg"
		removed  = "22222222222222222222222222222222.jpg"
		added    = "33333333333333333333333333333333.png"
	)
	previous := []string{retained, removed}
	blob := &referenceBlob{mediaBlobStub: mediaBlobStub{err: ErrStorageUnavailable}}
	service := &Service{blob: blob}
	same, err := service.PrepareReferences(previous, []string{removed, retained, retained})
	if err != nil || same.Changed() || len(blob.loaded) != 0 {
		t.Fatalf("same keys: changed=%t loads=%v err=%v", same.Changed(), blob.loaded, err)
	}
	empty, err := service.PrepareReferences(previous, nil)
	if err != nil || !empty.Changed() || len(blob.loaded) != 0 {
		t.Fatalf("remove all: changed=%t loads=%v err=%v", empty.Changed(), blob.loaded, err)
	}
	next := []string{retained, added, added}
	failed, err := service.PrepareReferences(previous, next)
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != CodeValidation || failed.Changed() || !slices.Equal(blob.loaded, []string{added}) {
		t.Fatalf("unavailable addition: changed=%t loads=%v err=%v", failed.Changed(), blob.loaded, err)
	}
	blob = &referenceBlob{mediaBlobStub: mediaBlobStub{data: []byte("image")}}
	service.blob = blob
	delta, err := service.PrepareReferences(previous, next)
	if err != nil || !delta.Changed() || !slices.Equal(blob.loaded, []string{added}) {
		t.Fatalf("replacement: changed=%t loads=%v err=%v", delta.Changed(), blob.loaded, err)
	}
}
