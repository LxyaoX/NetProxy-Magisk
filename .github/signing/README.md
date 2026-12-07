# 管理器签名材料

`testkey.x509.pem` 与 `testkey.pk8` 是 AOSP `build/make/target/product/security/testkey`
这一对公开测试密钥（Google 随 Android 源码发布，证书有效期至 2035-07-17），
不是本项目的私有密钥，也不提供任何来源可信度。CI 用它们签名 `NetProxy.apk`。

```
证书 SHA-256: a40da80a59d170caa950cf15c18c454d47a39b26989d8b640ecd745ba71bf5dc
```

同一个指纹固定在 `src/android/platform/src/main/java/com/fanjv/netproxy/platform/Main.java`
的 `MANAGER_CERTIFICATE_SHA256`：平台侧 `verifyManager` 用它决定是否信任管理器，
CI 在打包前用 `apksigner verify --print-certs` 比对，不一致直接失败。

- 换密钥：两份文件与 `MANAGER_CERTIFICATE_SHA256` 必须同时替换，漏改任何一处都会
  让管理器能装但授权失败；已安装旧签名的设备需要先卸载管理器。
- 需要真实的来源保证：改用私有密钥，把私钥放进 Secrets 或受控仓库，并同步指纹。
- `testkey.pk8` 是 PKCS#8 DER 二进制，`.gitattributes` 已标记 `-text`，不要做换行转换。
