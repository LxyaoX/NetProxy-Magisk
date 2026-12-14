package module

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sagernet/bbolt"
)

func writeTestCache(t *testing.T, path string) {
	t.Helper()
	db, err := bbolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatalf("打开测试缓存失败: %v", err)
	}
	defer db.Close()
	err = db.Update(func(tx *bbolt.Tx) error {
		selected, err := tx.CreateBucketIfNotExists([]byte("selected"))
		if err != nil {
			return err
		}
		if err = selected.Put([]byte("Proxy"), []byte("Auto")); err != nil {
			return err
		}
		mode, err := tx.CreateBucketIfNotExists([]byte("clash_mode"))
		if err != nil {
			return err
		}
		if err = mode.Put([]byte("mode"), []byte("Rule")); err != nil {
			return err
		}
		legacy, err := tx.CreateBucketIfNotExists([]byte("rule_set"))
		if err != nil {
			return err
		}
		if err = legacy.Put([]byte("geoip/cn"), []byte{1}); err != nil {
			return err
		}
		namespace, err := tx.CreateBucketIfNotExists([]byte("ref1nd"))
		if err != nil {
			return err
		}
		ruleSet, err := namespace.CreateBucketIfNotExists([]byte("rule_set"))
		if err != nil {
			return err
		}
		if err = ruleSet.Put([]byte("geoip/cn"), []byte{1}); err != nil {
			return err
		}
		other, err := namespace.CreateBucketIfNotExists([]byte("external_ui"))
		if err != nil {
			return err
		}
		return other.Put([]byte("last_path"), []byte("/tmp/ui"))
	})
	if err != nil {
		t.Fatalf("写入测试缓存失败: %v", err)
	}
}

func TestResetRuleSetCacheKeepsSelections(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cache.db")
	writeTestCache(t, path)

	root, err := configObject([]byte(`{"experimental":{"cache_file":{"enabled":true,"path":"cache.db"}}}`))
	if err != nil {
		t.Fatalf("解析测试配置失败: %v", err)
	}
	if err := resetRuleSetCache(root, dir); err != nil {
		t.Fatalf("清空规则集缓存失败: %v", err)
	}

	db, err := bbolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatalf("重新打开测试缓存失败: %v", err)
	}
	defer db.Close()
	err = db.View(func(tx *bbolt.Tx) error {
		if tx.Bucket([]byte("rule_set")) != nil {
			t.Error("旧版规则集桶未清理")
		}
		if tx.Bucket([]byte("selected")) == nil {
			t.Error("策略选择被误删")
		}
		if tx.Bucket([]byte("clash_mode")) == nil {
			t.Error("出站模式缓存被误删")
		}
		namespace := tx.Bucket([]byte("ref1nd"))
		if namespace == nil {
			t.Fatal("缓存命名空间被误删")
		}
		if namespace.Bucket([]byte("rule_set")) != nil {
			t.Error("规则集子桶未清理")
		}
		if namespace.Bucket([]byte("external_ui")) == nil {
			t.Error("规则集以外的子桶被误删")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("读取清理后的缓存失败: %v", err)
	}
}

func TestResetRuleSetCacheIgnoresDisabledCache(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"未启用缓存":   `{"log":{"level":"info"}}`,
		"缓存文件不存在": `{"experimental":{"cache_file":{"enabled":true,"path":"missing.db"}}}`,
	} {
		root, err := configObject([]byte(content))
		if err != nil {
			t.Fatalf("%s: 解析测试配置失败: %v", name, err)
		}
		if err := resetRuleSetCache(root, dir); err != nil {
			t.Errorf("%s: 不应报错，实际 %v", name, err)
		}
	}
}

func TestResetRuleSetCacheFromConfigReadsFile(t *testing.T) {
	dir := t.TempDir()
	cachePath := filepath.Join(dir, "cache.db")
	writeTestCache(t, cachePath)

	configPath := filepath.Join(dir, "runtime.json")
	if err := os.WriteFile(configPath, []byte(`{"experimental":{"cache_file":{"enabled":true,"path":"cache.db"}}}`), 0o600); err != nil {
		t.Fatalf("写入测试配置失败: %v", err)
	}
	if err := resetRuleSetCacheFromConfig(configPath, dir); err != nil {
		t.Fatalf("按配置文件清空规则集缓存失败: %v", err)
	}

	db, err := bbolt.Open(cachePath, 0o600, nil)
	if err != nil {
		t.Fatalf("重新打开测试缓存失败: %v", err)
	}
	defer db.Close()
	err = db.View(func(tx *bbolt.Tx) error {
		if tx.Bucket([]byte("rule_set")) != nil {
			t.Error("旧版规则集桶未清理")
		}
		namespace := tx.Bucket([]byte("ref1nd"))
		if namespace == nil || namespace.Bucket([]byte("rule_set")) != nil {
			t.Error("规则集子桶未清理")
		}
		if tx.Bucket([]byte("selected")) == nil {
			t.Error("策略选择被误删")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("读取清理后的缓存失败: %v", err)
	}
}

func TestOfflineSelectionWriteFailureKeepsPriorCache(t *testing.T) {
	dir := t.TempDir()
	root, err := configObject([]byte(`{"experimental":{"cache_file":{"enabled":true,"cache_id":"test"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "cache.db")
	open := func() *bbolt.DB {
		db, err := bbolt.Open(path, 0600, nil)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := open()
	ns := []byte("\x00test")
	key := []byte("Main")
	err = db.Update(func(tx *bbolt.Tx) error {
		namespace, err := tx.CreateBucket(ns)
		if err != nil {
			return err
		}
		bucket, err := namespace.CreateBucket([]byte("selected"))
		if err != nil {
			return err
		}
		return bucket.Put(key, []byte("cached"))
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// 目标是目录，临时文件可以写入，但原子替换必定失败。
	target := filepath.Join(dir, "config.json")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := saveOfflinePolicy(root, dir, "Main", "next", []byte("{}")); err == nil {
		t.Fatal("预期替换失败")
	}
	db = open()
	defer db.Close()
	if err := db.View(func(tx *bbolt.Tx) error {
		got := tx.Bucket(ns).Bucket([]byte("selected")).Get(key)
		if string(got) != "cached" {
			t.Error("配置写入失败后旧选择丢失")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
