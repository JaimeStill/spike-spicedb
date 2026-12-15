package settings

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"time"

	"github.com/standards-lab/go-core/config"
	"github.com/standards-lab/go-core/lifecycle"
	"github.com/standards-lab/go-core/logging"
	"github.com/standards-lab/go-database"
	"github.com/standards-lab/go-web-sdk"

	"github.com/JaimeStill/spike-spicedb/internal/changes"
)

// AllowDevelopmentCallers is the variable that must be true for the service
// to take each caller's word for who it is.
const AllowDevelopmentCallers = "SPIKE_ALLOW_DEVELOPMENT_CALLERS"

const (
	levelLimit      = "SPIKE_LEVEL_LIMIT"
	loopback        = "127.0.0.1"
	shutdownTimeout = 20 * time.Second
)

// Service is the service's configuration. Every part is finalized, and
// Server's host is a loopback address.
type Service struct {
	Settings
	Lifecycle lifecycle.Config
	Log       logging.Config
	Server    web.Config

	// LevelLimit is the deepest level a directory may be created at or moved
	// to, from 1 to changes.MaxLevelLimit.
	LevelLimit int
}

// LoadService reads the service's configuration: what [Load] requires, with
// task naming the mise task that sets it, and go-database's default pool. It
// also reads the overrides of go-web-sdk's SPIKE_SERVER variables, go-core's
// SPIKE_LOG variables, SPIKE_SHUTDOWN_TIMEOUT, which is 20 seconds when unset,
// and SPIKE_LEVEL_LIMIT, which is changes.MaxLevelLimit when unset and from 1
// to that when set. These are optional.
//
// The service doesn't authenticate its callers, so LoadService refuses to let
// it start unless [AllowDevelopmentCallers] is true and SPIKE_SERVER_HOST is a
// loopback IP address, which is 127.0.0.1 when unset. Its error joins every
// refusal.
func LoadService(task string) (Service, error) {
	stores, err := Load(task, database.Config{})
	limit, limitErr := readLevelLimit()
	cfg := Service{
		Settings:   stores,
		Lifecycle:  lifecycle.Config{ShutdownTimeout: config.Duration(shutdownTimeout)},
		Server:     web.Config{Host: loopback},
		LevelLimit: limit,
	}
	err = errors.Join(
		err,
		limitErr,
		developmentCallers(),
		labelled("lifecycle", cfg.Lifecycle.Finalize(prefix)),
		labelled("log", cfg.Log.Finalize(prefix)),
		labelled("server", cfg.Server.Finalize(prefix)),
		loopbackOnly(cfg.Server),
	)
	if err != nil {
		return Service{}, err
	}
	return cfg, nil
}

func readLevelLimit() (int, error) {
	value := os.Getenv(levelLimit)
	if value == "" {
		return changes.MaxLevelLimit, nil
	}
	limit, err := strconv.Atoi(value)
	if err != nil || limit < 1 || limit > changes.MaxLevelLimit {
		return 0, fmt.Errorf("%s is %q, not a whole number from 1 to %d", levelLimit, value, changes.MaxLevelLimit)
	}
	return limit, nil
}

func labelled(block string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("read the %s settings: %w", block, err)
}

func developmentCallers() error {
	if allowed, err := strconv.ParseBool(os.Getenv(AllowDevelopmentCallers)); err != nil || !allowed {
		return fmt.Errorf("%s is not true; the service doesn't authenticate its callers, so it starts only where that is allowed", AllowDevelopmentCallers)
	}
	return nil
}

func loopbackOnly(server web.Config) error {
	if host, err := netip.ParseAddr(server.Host); err != nil || !host.IsLoopback() {
		return fmt.Errorf("%s is %q, not a loopback IP address; the service doesn't authenticate its callers, so it listens on nothing else", server.Env.Host, server.Host)
	}
	return nil
}
