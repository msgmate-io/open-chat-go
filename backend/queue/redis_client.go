package queue

import (
	"context"
	"fmt"
	"time"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
)

// NewGoRedisClient derives a plain go-redis client from the connection options
// the queue already resolved (external redis, failover/sentinel, or the
// embedded miniredis fallback).
//
// It exists so the live streaming state hot cache (ci#1282,
// backend/streamstate) reuses the exact Redis instance that backs asynq
// instead of resolving REDIS_* a second time - which would silently point the
// cache at a different database when embedded redis is in use.
//
// The returned client is never nil when err is nil.
func NewGoRedisClient(connOpt asynq.RedisConnOpt) (*redis.Client, error) {
	switch opt := connOpt.(type) {
	case asynq.RedisClientOpt:
		return redis.NewClient(&redis.Options{
			Addr:      opt.Addr,
			Username:  opt.Username,
			Password:  opt.Password,
			DB:        opt.DB,
			TLSConfig: opt.TLSConfig,
		}), nil
	case asynq.RedisFailoverClientOpt:
		return redis.NewFailoverClient(&redis.FailoverOptions{
			MasterName:    opt.MasterName,
			SentinelAddrs: opt.SentinelAddrs,
			Username:      opt.Username,
			Password:      opt.Password,
			DB:            opt.DB,
			TLSConfig:     opt.TLSConfig,
		}), nil
	case nil:
		return nil, fmt.Errorf("redis conn options are nil")
	default:
		return nil, fmt.Errorf("unsupported redis connection options %T", connOpt)
	}
}

// PingGoRedis verifies the derived client actually talks to the server. The
// caller installs the client as the streaming hot cache only when this passes,
// so a broken Redis never turns into per-tick errors on the streaming path.
func PingGoRedis(client *redis.Client, timeout time.Duration) error {
	if client == nil {
		return fmt.Errorf("redis client is nil")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return client.Ping(ctx).Err()
}
