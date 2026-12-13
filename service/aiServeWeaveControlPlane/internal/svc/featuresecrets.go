package svc

import (
	"crypto/hkdf"
	"crypto/sha256"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
)

// HKDF info strings for the keys derived from Auth.AccessSecret. Each feature
// has its own, so one derived key never opens another feature's ciphertext.
// Changing a string makes every credential saved under it unreadable.
//
// 从 Auth.AccessSecret 派生密钥所用的 HKDF info。每个功能各用一个，派生出的密钥打不开
// 其他功能的密文。改动这些字符串会让其下保存的凭据全部无法读取。
const (
	tenantStorageKeyInfo = "aisw-tenant-storage-master-key/v1"
	arkKeyInfo           = "aisw-ark-master-key/v1"
	emailKeyInfo         = "aisw-email-master-key/v1"
)

// featureSecrets returns the master key a feature encrypts credentials with:
// the inline key, else the key file, else a 32-byte key derived from
// accessSecret with HKDF-SHA256 under info. Replicas share accessSecret, so
// they derive the same key.
//
// featureSecrets 返回某个功能加密凭据所用的主密钥：优先用直接给出的密钥，其次密钥文件，
// 都没有时用 HKDF-SHA256 以 info 从 accessSecret 派生 32 字节密钥。各副本共用
// accessSecret，因此派生出同一把密钥。
func featureSecrets(key, keyFile, accessSecret, info string) (*logic.ProviderSecrets, error) {
	switch {
	case key != "":
		return logic.ParseProviderSecrets(key)
	case keyFile != "":
		return logic.LoadProviderSecrets(keyFile)
	}
	derived, err := deriveMasterKey(accessSecret, info)
	if err != nil {
		return nil, err
	}
	return logic.NewProviderSecrets(derived)
}

// deriveMasterKey is HKDF-SHA256 of accessSecret under info, 32 bytes.
// deriveMasterKey 是以 info 对 accessSecret 做 HKDF-SHA256 得到的 32 字节密钥。
func deriveMasterKey(accessSecret, info string) ([]byte, error) {
	return hkdf.Key(sha256.New, []byte(accessSecret), nil, info, 32)
}
