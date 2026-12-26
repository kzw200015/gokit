package devcmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/testcontainers/testcontainers-go"
	tclog "github.com/testcontainers/testcontainers-go/log"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/kzw200015/gokit/database/pgcontainer"
)

// goTestValueFlags 是 go test 中接受独立后置参数（非 -flag=val 形式）的标准 flag（统一按单横杠名索引）。
var goTestValueFlags = map[string]bool{
	"-C": true, "-o": true, "-p": true, "-run": true, "-skip": true, "-list": true, "-shuffle": true,
	"-bench": true, "-benchtime": true, "-count": true, "-cpu": true, "-parallel": true, "-timeout": true,
	"-tags": true, "-ldflags": true, "-gcflags": true, "-asmflags": true, "-vet": true,
	"-buildmode": true, "-compiler": true, "-toolexec": true, "-overlay": true, "-pgo": true,
	"-coverpkg": true, "-coverprofile": true, "-covermode": true, "-outputdir": true,
	"-exec": true, "-fuzz": true, "-fuzztime": true, "-fuzzminimizetime": true,
	"-blockprofile": true, "-cpuprofile": true, "-memprofile": true, "-mutexprofile": true,
	"-trace": true, "-mod": true, "-modfile": true, "-pkgdir": true,
}

func terminatePostgres(ctr testcontainers.Container) {
	if err := pgcontainer.Terminate(ctr); err != nil {
		fmt.Fprintf(os.Stderr, "terminate postgres: %v\n", err)
	}
}

func isShortFlag(norm string) bool {
	return norm == "-short" || norm == "-short=true" || norm == "-short=1" ||
		norm == "-test.short" || norm == "-test.short=true" || norm == "-test.short=1"
}

// normalizeTestArgs 识别 -short（含 --short / -short=1 / -test.short），并在未显式传入包路径时自动补齐 ./...，
// 避免模块根目录无 .go 文件导致 `go run ./cmd/dev test -race` 这类调用报错。
func normalizeTestArgs(args []string) (normalized []string, short bool) {
	hasPkg := false
	insertAt := len(args)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			insertAt = i
			break
		}
		if strings.HasPrefix(arg, "-") {
			norm := arg
			if strings.HasPrefix(norm, "--") {
				norm = norm[1:]
			}
			if isShortFlag(norm) {
				short = true
				continue
			}
			if !strings.Contains(norm, "=") && goTestValueFlags[norm] && i+1 < len(args) {
				i++
			}
			continue
		}
		hasPkg = true
	}

	if hasPkg {
		return args, short
	}
	return slices.Insert(slices.Clone(args), insertAt, "./..."), short
}

func (c Config) cmdTest(ctx context.Context, args []string) error {
	args, short := normalizeTestArgs(args)
	if short {
		return runCmd(ctx, nil, "go", append([]string{"test"}, args...)...)
	}
	if c.PG.Migrate == nil {
		return errors.New("devcmd: PG.Migrate is required for non-short test command")
	}

	tclog.SetDefault(tclog.NewNoopLogger())

	var (
		pgCtr        *postgres.PostgresContainer
		pgDSN        string
		pgErr        error
		extraEnv     []string
		extraCleanup func()
		extraErr     error
		wg           sync.WaitGroup
	)
	wg.Go(func() {
		pgCtr, pgDSN, pgErr = pgcontainer.Start(ctx, c.PG, c.TestMaxConns)
	})
	if c.TestEnv != nil {
		wg.Go(func() {
			extraEnv, extraCleanup, extraErr = c.TestEnv(ctx)
		})
	}
	wg.Wait()

	defer func() {
		terminatePostgres(pgCtr)
		if extraCleanup != nil {
			extraCleanup()
		}
	}()

	if pgErr != nil {
		return pgErr
	}
	if extraErr != nil {
		return extraErr
	}

	if err := pgcontainer.MigrateTemplate(ctx, pgDSN, c.PG.Migrate); err != nil {
		return err
	}

	env := append([]string{c.PG.EnvPGDSN + "=" + pgDSN}, extraEnv...)
	return runCmd(ctx, env, "go", append([]string{"test"}, args...)...)
}
