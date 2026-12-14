package module

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/paths"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/service"
	"github.com/sagernet/bbolt"
)

// 规则集记录在旧版位于顶层桶，reF1nd 分支写在 ref1nd 命名空间的子桶，两处都要清理。
const (
	cacheNamespaceBucket = "ref1nd"
	ruleSetCacheBucket   = "rule_set"
)

// cacheDB 打开配置声明的选择缓存；缓存关闭或文件不存在时返回 nil。
func cacheDB(root map[string]jsontext.Value, dir string) (*bbolt.DB, string, error) {
	var experimental struct {
		Cache struct {
			Enabled bool   `json:"enabled"`
			Path    string `json:"path"`
			ID      string `json:"cache_id"`
		} `json:"cache_file"`
	}
	if raw := root["experimental"]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &experimental); err != nil {
			return nil, "", err
		}
	}
	cache := experimental.Cache
	if !cache.Enabled {
		return nil, "", nil
	}
	if cache.Path == "" {
		cache.Path = "cache.db"
	}
	if !filepath.IsAbs(cache.Path) {
		cache.Path = filepath.Join(dir, cache.Path)
	}
	info, err := os.Stat(cache.Path)
	if os.IsNotExist(err) {
		return nil, "", nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("sing-box 缓存不是普通文件: %s", cache.Path)
	}
	db, err := bbolt.Open(cache.Path, 0o600, &bbolt.Options{
		Timeout: time.Second,
		OpenFile: func(name string, flag int, mode os.FileMode) (*os.File, error) {
			return os.OpenFile(name, flag&^os.O_CREATE, mode)
		},
	})
	if err != nil {
		return nil, "", fmt.Errorf("打开 sing-box 缓存失败: %w", err)
	}
	return db, cache.ID, nil
}

// 核心优先恢复缓存。配置替换失败时让缓存事务一并回滚，只移除目标组的冲突项。
func saveOfflinePolicy(root map[string]jsontext.Value, dir, group, member string, updated []byte) error {
	save := func() error {
		if updated == nil {
			return nil
		}
		return writeConfigAtomic(paths.SingBoxConfig(dir), updated, 0o600)
	}
	db, cacheID, err := cacheDB(root, dir)
	if err != nil {
		return policySelectionError("cache_failed", "无法打开 sing-box 选择缓存，默认节点未修改")
	}
	if db == nil {
		return save()
	}
	defer db.Close()
	var saveErr error
	saved := false
	err = db.Update(func(tx *bbolt.Tx) error {
		const selection = "selected"
		bucket := tx.Bucket([]byte(selection))
		if cacheID != "" {
			bucket = nil
			if namespace := tx.Bucket(append([]byte{0}, cacheID...)); namespace != nil {
				bucket = namespace.Bucket([]byte(selection))
			}
		}
		if bucket != nil {
			key := []byte(group)
			if previous := bucket.Get(key); len(previous) > 0 && string(previous) != member {
				if err := bucket.Delete(key); err != nil {
					return err
				}
			}
		}
		saveErr = save()
		saved = saveErr == nil && updated != nil
		return saveErr
	})
	if saveErr != nil {
		return saveErr
	}
	if err != nil {
		if saved {
			return &service.Error{Code: "policy.cache_failed", Message: "默认节点已保存，但选择缓存未确认，请重新核对", Data: map[string]any{"persisted": true}}
		}
		return policySelectionError("cache_failed", "无法清除该策略组的旧选择，默认节点未修改")
	}
	return nil
}

// resetRuleSetCache 删除规则集缓存记录，让内核启动时以磁盘文件为准。
// 模块升级会整体替换内置规则，缓存里的摘要随之失效；留着记录会让内核在启动
// 阶段同步重下规则集，出站被拦时连接失败，内核在就绪前退出。
func resetRuleSetCache(root map[string]jsontext.Value, dir string) error {
	db, cacheID, err := cacheDB(root, dir)
	if err != nil || db == nil {
		return err
	}
	defer db.Close()
	return db.Update(func(tx *bbolt.Tx) error {
		if cacheID != "" {
			rootBucket := tx.Bucket(append([]byte{0}, cacheID...))
			if rootBucket == nil {
				return nil
			}
			if rootBucket.Bucket([]byte(ruleSetCacheBucket)) != nil {
				if err := rootBucket.DeleteBucket([]byte(ruleSetCacheBucket)); err != nil {
					return err
				}
			}
			namespace := rootBucket.Bucket([]byte(cacheNamespaceBucket))
			if namespace == nil || namespace.Bucket([]byte(ruleSetCacheBucket)) == nil {
				return nil
			}
			return namespace.DeleteBucket([]byte(ruleSetCacheBucket))
		}
		if tx.Bucket([]byte(ruleSetCacheBucket)) != nil {
			if err := tx.DeleteBucket([]byte(ruleSetCacheBucket)); err != nil {
				return err
			}
		}
		namespace := tx.Bucket([]byte(cacheNamespaceBucket))
		if namespace == nil || namespace.Bucket([]byte(ruleSetCacheBucket)) == nil {
			return nil
		}
		return namespace.DeleteBucket([]byte(ruleSetCacheBucket))
	})
}

// resetRuleSetCacheFromConfig 在启动前按运行时配置文件定位缓存并清空规则集记录。
func resetRuleSetCacheFromConfig(configPath, dir string) error {
	content, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	root, err := configObject(content)
	if err != nil {
		return err
	}
	return resetRuleSetCache(root, dir)
}
