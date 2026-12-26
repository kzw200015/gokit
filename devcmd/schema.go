package devcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	tclog "github.com/testcontainers/testcontainers-go/log"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/kzw200015/gokit/database/pgcontainer"
)

func (c Config) cmdSchema(ctx context.Context) error {
	if c.PG.Migrate == nil {
		return errors.New("devcmd: PG.Migrate is required for schema command")
	}
	tclog.SetDefault(tclog.NewNoopLogger())

	ctr, dsn, err := pgcontainer.Start(ctx, c.PG, 0)
	if err != nil {
		return err
	}
	defer terminatePostgres(ctr)

	if err := pgcontainer.MigrateTemplate(ctx, dsn, c.PG.Migrate); err != nil {
		return err
	}

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("parse dsn: %w", err)
	}
	user := cfg.ConnConfig.User
	if user == "" {
		user = "postgres"
	}
	dump, err := pgDumpSchema(ctx, ctr, user, cfg.ConnConfig.Database)
	if err != nil {
		return err
	}

	header := fmt.Sprintf("-- 由 go run ./cmd/dev schema 根据 %s 生成，不要手改。表结构以迁移为准，这里只用来查看。\n\n", filepath.ToSlash(c.MigrationsDir))
	if err := os.WriteFile(c.SchemaPath, []byte(header+dump), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", c.SchemaPath, err)
	}
	fmt.Printf("wrote %s\n", c.SchemaPath)
	return nil
}

func pgDumpSchema(ctx context.Context, ctr *postgres.PostgresContainer, user, dbName string) (string, error) {
	code, reader, err := ctr.Exec(ctx, []string{
		"pg_dump", "-U", user, "-d", dbName,
		"--schema-only", "--no-owner", "--no-privileges",
		"-T", "public.goose_db_version",
		"-T", "public.goose_lock",
	}, tcexec.Multiplexed())
	if err != nil {
		return "", fmt.Errorf("pg_dump %s: %w", dbName, err)
	}
	raw, err := io.ReadAll(reader)
	if err != nil {
		return "", fmt.Errorf("read pg_dump %s: %w", dbName, err)
	}
	if code != 0 {
		return "", fmt.Errorf("pg_dump %s exited %d: %s", dbName, code, strings.TrimSpace(string(raw)))
	}
	return cleanPgDumpOutput(string(raw)), nil
}

// cleanPgDumpOutput 去掉 pg_dump 顶格输出的随机 \restrict/\unrestrict、会话 SET、search_path 设定与块注释，保留纯 DDL。
func cleanPgDumpOutput(raw string) string {
	var lines []string
	prevBlank := true
	for line := range strings.SplitSeq(raw, "\n") {
		if strings.HasPrefix(line, `\restrict `) ||
			strings.HasPrefix(line, `\unrestrict `) ||
			strings.HasPrefix(line, "--") ||
			strings.HasPrefix(line, "SET ") ||
			strings.HasPrefix(line, "SELECT pg_catalog.set_config(") {
			continue
		}
		if strings.TrimSpace(line) == "" {
			if prevBlank {
				continue
			}
			prevBlank = true
			lines = append(lines, "")
			continue
		}
		prevBlank = false
		lines = append(lines, line)
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}
