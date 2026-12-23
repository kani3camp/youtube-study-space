package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// repo は、正本のフォルダ。読み書きはすべて os.Root を通し、シンボリックリンクなどで
// フォルダの外へ出るパスは、読むことも書くこともできない。
type repo struct {
	dir  string
	root *os.Root
}

func openRepo(dir string) (*repo, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("フォルダ %s を開けません: %w", dir, err)
	}
	return &repo{dir: dir, root: root}, nil
}

func (r *repo) close() {
	_ = r.root.Close() //nolint:errcheck // 読み取り中心で、閉じる失敗は結果を変えない。
}

func (r *repo) readFile(rel string) ([]byte, error) {
	body, err := r.root.ReadFile(filepath.FromSlash(rel))
	if err != nil {
		return nil, fmt.Errorf("%s を読めません: %w", rel, err)
	}
	return body, nil
}

func (r *repo) lstat(rel string) (fs.FileInfo, error) {
	info, err := r.root.Lstat(filepath.FromSlash(rel))
	if err != nil {
		return nil, fmt.Errorf("%s を調べられません: %w", rel, err)
	}
	return info, nil
}

// exists は、rel がある（シンボリックリンクそのものも含む）かどうか。
// ないことと、調べられないこと（フォルダの外へ出るパスなど）は区別する。
func (r *repo) exists(rel string) (bool, error) {
	_, err := r.lstat(rel)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, err
	}
}

// imagesFolder は images/ が使えるかを返す。ないときは present=false で、問題ではない。
// シンボリックリンクや通常でないものは problem にする（中を読まない）。
func (r *repo) imagesFolder() (present bool, problem string) {
	info, err := r.lstat(imagesDirName)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, ""
	case err != nil:
		return false, imagesDirName + "/ を調べられません（フォルダの外を指していないか確かめてください）"
	case !info.IsDir():
		return false, imagesDirName + "/ が通常のフォルダではありません（シンボリックリンクは使えません）。フォルダそのものにしてください"
	}
	return true, ""
}

// writeFileAtomic は、書きかけのファイルを残さないよう、同じフォルダの一時ファイルから置き換える。
func (r *repo) writeFileAtomic(rel string, data []byte) error {
	rel = filepath.FromSlash(rel)
	if err := r.root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		return fmt.Errorf("フォルダを作れません: %w", err)
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return fmt.Errorf("一時ファイルの名前を作れません: %w", err)
	}
	tmp := filepath.Join(filepath.Dir(rel), ".menu-json-"+hex.EncodeToString(suffix[:])+".tmp")
	file, err := r.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("一時ファイルを作れません: %w", err)
	}
	defer r.root.Remove(tmp) //nolint:errcheck // 置き換えに成功したあとは存在しない。
	if _, err := file.Write(data); err != nil {
		file.Close() //nolint:errcheck // 書き込みの失敗を優先して返す。
		return fmt.Errorf("書き込めません: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("書き込みを終えられません: %w", err)
	}
	if err := r.root.Rename(tmp, rel); err != nil {
		return fmt.Errorf("置き換えられません: %w", err)
	}
	return nil
}

// sameFolder は、a と b が（シンボリックリンクを解決したあとで）同じフォルダか。
func sameFolder(a, b string) (bool, error) {
	infoA, err := os.Stat(a)
	if err != nil {
		return false, fmt.Errorf("%s を調べられません: %w", a, err)
	}
	infoB, err := os.Stat(b)
	if err != nil {
		return false, fmt.Errorf("%s を調べられません: %w", b, err)
	}
	return os.SameFile(infoA, infoB), nil
}
