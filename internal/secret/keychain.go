// Package secret 负责把供应商凭据保存到操作系统安全存储，并为无桌面环境提供测试用内存实现。
package secret

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/zalando/go-keyring"
)

const (
	serviceName = "walle"
	accountFmt  = "provider/%s"

	// Windows Credential Manager 的单条凭据上限为 2560 字节；超限值由本包透明分块。
	maxKeyringValueBytes = 2560
	secretChunkBytes     = 2048
	chunkedSecretPrefix  = "walle-chunked-v1:"
)

// headless 模式（CI/无桌面环境）下退化为进程内内存存储，保证可测性。
var (
	memMu      sync.RWMutex
	providerMu sync.Mutex // 保护清单与分块的完整读写，防止读取途中旧分块被轮换清理
	memStore   = map[string]string{}
	useMem     = os.Getenv("WALLE_INSECURE_MEM_KEYRING") == "1"
)

// 测试二进制默认使用内存回退，避免历史测试残留占满 Windows Credential Manager；
// 需要真机验收时显式设置 WALLE_TEST_REAL_KEYRING=1。
func init() {
	if os.Getenv("WALLE_TEST_REAL_KEYRING") == "1" {
		return
	}
	if strings.HasSuffix(os.Args[0], ".test") || strings.HasSuffix(os.Args[0], ".test.exe") {
		useMem = true
	}
}

// keyringSet 写 Keychain（内存回退模式用于 CI/无桌面环境）。
func keyringSet(service, account, value string) error {
	if useMem {
		if len(value) > maxKeyringValueBytes {
			return keyring.ErrSetDataTooBig
		}
		memMu.Lock()
		memStore[service+"|"+account] = value
		memMu.Unlock()
		return nil
	}
	return keyring.Set(service, account, value)
}

// keyringGet 读 Keychain（内存回退模式用于 CI/无桌面环境）。
func keyringGet(service, account string) (string, error) {
	if useMem {
		memMu.RLock()
		v, ok := memStore[service+"|"+account]
		memMu.RUnlock()
		if !ok {
			return "", keyring.ErrNotFound
		}
		return v, nil
	}
	return keyring.Get(service, account)
}

// keyringDelete 删 Keychain 条目（内存回退模式用于 CI/无桌面环境）。
func keyringDelete(service, account string) error {
	if useMem {
		memMu.Lock()
		delete(memStore, service+"|"+account)
		memMu.Unlock()
		return nil
	}
	return keyring.Delete(service, account)
}

// SetProviderKey 存储 Provider 凭据；超过系统单条上限时透明拆分为多个 Keychain 条目。
func SetProviderKey(providerID, value string) error {
	providerMu.Lock()
	defer providerMu.Unlock()
	account := providerAccount(providerID)
	previous, _ := keyringGet(serviceName, account)
	if err := keyringSet(serviceName, account, value); err == nil {
		cleanupPreviousChunks(account, previous, "")
		return nil
	} else if !errors.Is(err, keyring.ErrSetDataTooBig) {
		return err
	}
	return setChunkedProviderKey(account, value, previous)
}

// GetProviderKey 读取 Provider 凭据。返回空字符串表示未设置。
func GetProviderKey(providerID string) (string, error) {
	providerMu.Lock()
	defer providerMu.Unlock()
	account := providerAccount(providerID)
	raw, err := keyringGet(serviceName, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	manifest, chunked, err := parseChunkManifest(raw)
	if err != nil {
		return "", err
	}
	if !chunked {
		return raw, nil
	}
	encoded := make([]byte, 0, secretChunkBytes*manifest.count)
	for i := 0; i < manifest.count; i++ {
		part, err := keyringGet(serviceName, chunkAccount(account, manifest.generation, i))
		if errors.Is(err, keyring.ErrNotFound) {
			return "", fmt.Errorf("读取分块凭据失败: %w", err)
		}
		if err != nil {
			return "", err
		}
		encoded = append(encoded, part...)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(string(encoded))
	if err != nil {
		return "", fmt.Errorf("解析分块凭据失败: %w", err)
	}
	digest := sha256.Sum256(decoded)
	if hex.EncodeToString(digest[:]) != manifest.digest {
		return "", errors.New("凭据完整性校验失败")
	}
	return string(decoded), nil
}

// DeleteProviderKey 删除 Provider 凭据及其全部分块。
func DeleteProviderKey(providerID string) error {
	providerMu.Lock()
	defer providerMu.Unlock()
	account := providerAccount(providerID)
	raw, err := keyringGet(serviceName, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	manifest, chunked, parseErr := parseChunkManifest(raw)
	if chunked && parseErr == nil {
		for i := 0; i < manifest.count; i++ {
			if err := keyringDelete(serviceName, chunkAccount(account, manifest.generation, i)); err != nil && !errors.Is(err, keyring.ErrNotFound) {
				return err
			}
		}
	}
	if err := keyringDelete(serviceName, account); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return parseErr
}

type chunkManifest struct {
	generation string
	count      int
	digest     string
}

func providerAccount(providerID string) string {
	return fmt.Sprintf(accountFmt, providerID)
}

func chunkAccount(account, generation string, index int) string {
	return fmt.Sprintf("%s/chunks/%s/%06d", account, generation, index)
}

func setChunkedProviderKey(account, value, previous string) error {
	digest := sha256.Sum256([]byte(value))
	// 每次写入独立分代：同值重试失败时只能清理本次新分块，不能删除仍由旧清单引用的内容。
	generation := rand.Text()
	encoded := base64.RawURLEncoding.EncodeToString([]byte(value))
	count := (len(encoded) + secretChunkBytes - 1) / secretChunkBytes
	if count == 0 {
		count = 1
	}
	for i := 0; i < count; i++ {
		start := i * secretChunkBytes
		end := start + secretChunkBytes
		if end > len(encoded) {
			end = len(encoded)
		}
		if err := keyringSet(serviceName, chunkAccount(account, generation, i), encoded[start:end]); err != nil {
			deleteChunks(account, generation, count)
			return err
		}
	}
	manifest := fmt.Sprintf("%s%s:%d:%s", chunkedSecretPrefix, generation, count, hex.EncodeToString(digest[:]))
	if err := keyringSet(serviceName, account, manifest); err != nil {
		deleteChunks(account, generation, count)
		return err
	}
	cleanupPreviousChunks(account, previous, generation)
	return nil
}

func parseChunkManifest(value string) (chunkManifest, bool, error) {
	if !strings.HasPrefix(value, chunkedSecretPrefix) {
		return chunkManifest{}, false, nil
	}
	parts := strings.Split(strings.TrimPrefix(value, chunkedSecretPrefix), ":")
	if len(parts) != 3 || parts[0] == "" || parts[2] == "" {
		return chunkManifest{}, true, errors.New("分块凭据清单损坏")
	}
	count, err := strconv.Atoi(parts[1])
	if err != nil || count <= 0 || count > 1024 {
		return chunkManifest{}, true, errors.New("分块凭据数量无效")
	}
	if _, err := hex.DecodeString(parts[2]); err != nil || len(parts[2]) != sha256.Size*2 {
		return chunkManifest{}, true, errors.New("分块凭据校验值无效")
	}
	return chunkManifest{generation: parts[0], count: count, digest: parts[2]}, true, nil
}

func cleanupPreviousChunks(account, previous, currentGeneration string) {
	manifest, chunked, err := parseChunkManifest(previous)
	if err != nil || !chunked || manifest.generation == currentGeneration {
		return
	}
	deleteChunks(account, manifest.generation, manifest.count)
}

func deleteChunks(account, generation string, count int) {
	for i := 0; i < count; i++ {
		_ = keyringDelete(serviceName, chunkAccount(account, generation, i))
	}
}
