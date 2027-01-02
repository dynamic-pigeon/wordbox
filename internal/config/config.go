// Package config 数据目录与其中唯一的配置文件 config.json（目前只存 API token）。
//
// 数据目录默认 ./data（或环境变量 WORDBOX_DATA），里面是：
//
//	wordbox.db    SQLite 词库
//	config.json   {"token": "...", "created_at": "..."}  给 AI / MCP 用的 Bearer token
package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wordbox/internal/auth"
)

// FileName 配置文件名。
const FileName = "config.json"

// DBName 数据库文件名。
const DBName = "wordbox.db"

// Dir 解析数据目录：参数 > WORDBOX_DATA > ./data。
func Dir(flag string) string {
	if d := strings.TrimSpace(flag); d != "" {
		return d
	}
	if d := strings.TrimSpace(os.Getenv("WORDBOX_DATA")); d != "" {
		return d
	}
	return "data"
}

// DBPath 数据目录里的数据库路径。
func DBPath(dir string) string { return filepath.Join(dir, DBName) }

// File config.json 的内容。
type File struct {
	Token     string `json:"token"`
	CreatedAt string `json:"created_at"`
}

// Read 读取 config.json；文件不存在返回零值。
func Read(dir string) (File, error) {
	var f File
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return f, fmt.Errorf("%s 不是合法 JSON: %w", filepath.Join(dir, FileName), err)
	}
	return f, nil
}

// Token 返回当前 token：优先环境变量 WORDBOX_TOKEN，其次 config.json；两处都没有返回 ""。
func Token(dir string) (string, error) {
	if t := strings.TrimSpace(os.Getenv("WORDBOX_TOKEN")); t != "" {
		return t, nil
	}
	f, err := Read(dir)
	return strings.TrimSpace(f.Token), err
}

// EnsureToken 返回当前 token，没有就生成一个并写入 config.json。
func EnsureToken(dir string) (string, error) {
	t, err := Token(dir)
	if err != nil {
		return "", err
	}
	if t != "" {
		return t, nil
	}
	return Rotate(dir)
}

// Rotate 生成新 token 并写入 config.json（覆盖）。
func Rotate(dir string) (string, error) {
	t, err := auth.NewToken()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	raw, _ := json.MarshalIndent(File{Token: t, CreatedAt: time.Now().Format(time.RFC3339)}, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, FileName), raw, 0o600); err != nil {
		return "", err
	}
	return t, nil
}

// TokenFromEnv 是否通过环境变量指定了 token（此时 config.json 不生效）。
func TokenFromEnv() bool { return strings.TrimSpace(os.Getenv("WORDBOX_TOKEN")) != "" }

// WatchToken 每 interval 看一眼 config.json 里的 token，变了就调用 onChange（服务用它热加载轮换后的 token）。
// token 来自环境变量时无事可做，直接返回。ctx 结束时停止。
func WatchToken(ctx context.Context, dir string, interval time.Duration, onChange func(string)) {
	if TokenFromEnv() {
		return
	}
	go func() {
		last, _ := Token(dir)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				cur, err := Token(dir)
				if err == nil && cur != "" && cur != last {
					last = cur
					onChange(cur)
				}
			}
		}
	}()
}
