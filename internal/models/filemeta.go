package models

import (
	"crypto/sha256"
	"encoding/hex"
	"mime"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"localsend-cli/internal/utils"
)

// FileMetadata contains optional file timestamp information
type FileMetadata struct {
	Modified string `json:"modified,omitempty"`
	Accessed string `json:"accessed,omitempty"`
}

type FileMeta struct {
	Id       string        `json:"id"`
	Filename string        `json:"fileName"`
	Size     int64         `json:"size"`
	FileMIME string        `json:"fileType"`
	Checksum string        `json:"sha256,omitempty"`
	Preview  string        `json:"preview,omitempty"`
	Metadata *FileMetadata `json:"metadata,omitempty"`
	FullPath string        `json:"-"`
	// Content is the in-memory body of a file that has no FullPath.
	Content []byte `json:"-"`
}

// MaxMessageBytes is the largest text sent as a message: the preview of a
// single text file, which LocalSend receivers show without downloading it.
// Matches LocalSend v1.19.1 (16 KiB); longer text is sent as a plain .txt file.
const MaxMessageBytes = 16 * 1024

// GenTextFileMeta describes text sent in place of files, named and typed as
// LocalSend clients name text messages.
func GenTextFileMeta(text []byte) FileMeta {
	id := uuid.NewString()
	checksum := sha256.Sum256(text)
	meta := FileMeta{
		Id:       id,
		Filename: id + ".txt",
		Size:     int64(len(text)),
		FileMIME: "text/plain",
		Checksum: hex.EncodeToString(checksum[:]),
		Content:  text,
	}
	if len(text) <= MaxMessageBytes {
		meta.Preview = string(text)
	}
	return meta
}

func GenFileMeta(fpath string) (FileMeta, error) {
	fd, err := os.Stat(fpath)
	if err != nil {
		return FileMeta{}, err
	}

	checksum, err := utils.SHA256ofFile(fpath)
	if err != nil {
		return FileMeta{}, err
	}

	fileType := mime.TypeByExtension(filepath.Ext(fpath))
	if fileType == "" {
		fileType = "text/plain"
	}

	return FileMeta{
		Id:       uuid.NewString(),
		Filename: fd.Name(),
		Size:     fd.Size(),
		FileMIME: fileType,
		Checksum: checksum,
		Metadata: &FileMetadata{
			Modified: fd.ModTime().Format(time.RFC3339Nano),
			Accessed: getAccessTime(fd).Format(time.RFC3339Nano),
		},
		FullPath: fpath,
	}, nil
}

// GenFileMetaWithBase generates file metadata with the filename set to the
// relative path from baseDir. This preserves directory structure when sending
// folders. The relative path uses forward slashes for protocol compatibility.
//
// Example: GenFileMetaWithBase("/tmp/Photos/Summer/beach.jpg", "/tmp")
// produces Filename: "Photos/Summer/beach.jpg"
func GenFileMetaWithBase(fpath string, baseDir string) (FileMeta, error) {
	fd, err := os.Stat(fpath)
	if err != nil {
		return FileMeta{}, err
	}

	checksum, err := utils.SHA256ofFile(fpath)
	if err != nil {
		return FileMeta{}, err
	}

	fileType := mime.TypeByExtension(filepath.Ext(fpath))
	if fileType == "" {
		fileType = "text/plain"
	}

	// Calculate relative path from baseDir
	relPath, err := filepath.Rel(baseDir, fpath)
	if err != nil {
		return FileMeta{}, err
	}

	// Normalize to forward slashes for protocol compatibility
	relPath = filepath.ToSlash(relPath)

	return FileMeta{
		Id:       uuid.NewString(),
		Filename: relPath, // Relative path instead of fd.Name()
		Size:     fd.Size(),
		FileMIME: fileType,
		Checksum: checksum,
		Metadata: &FileMetadata{
			Modified: fd.ModTime().Format(time.RFC3339Nano),
			Accessed: getAccessTime(fd).Format(time.RFC3339Nano),
		},
		FullPath: fpath,
	}, nil
}
