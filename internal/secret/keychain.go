package secret

import (
	"log"
	"os"
	"sync"

	"github.com/zalando/go-keyring"
)

const (
	serviceName = "walle"
	accountFmt  = "provider/%s"
)

// headless 模式（CI/无桌面环境）下退化为进程内内存存储，保证可测性。
var (
	memMu    sync.RWMutex
	memStore = map[string]string{}
	useMem   = os.Getenv("WALLE_INSECURE_MEM_KEYRING") == "1"
)

// keyringSet 写 Keychain（内存回退模式用于 CI/无桌面环境）。
func keyringSet(service, account, value string) error {
	if useMem {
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

// SetProviderKey 存储 Provider 的 API Key 到 OS Keychain。
func SetProviderKey(providerID, apiKey string) error {
	if err := keyringSet(serviceName, "provider/"+providerID, apiKey); err != nil {
		return err
	}
	log.Printf("[secret] api key stored for provider %s", providerID)
	return nil
}

// GetProviderKey 读取 API Key。返回空字符串表示未设置。
func GetProviderKey(providerID string) (string, error) {
	v, err := keyringGet(serviceName, "provider/"+providerID)
	if err == keyring.ErrNotFound {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return v, nil
}

// DeleteProviderKey 删除 API Key。
func DeleteProviderKey(providerID string) error {
	if err := keyringDelete(serviceName, "provider/"+providerID); err != nil && err != keyring.ErrNotFound {
		return err
	}
	return nil
}
