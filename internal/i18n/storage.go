package i18n

// StorageMessages contains the connection chooser and form text for storage hosts.
type StorageMessages struct {
	S3Description, WebDAVDescription                     string
	Endpoint, AccessKey, SecretKey, Bucket, Region       string
	StartDirectory, StartPrefix, VirtualHosted, Insecure string
	InvalidEndpoint, InvalidRoot, InvalidBucket          string
	MissingKeys, HTTPSRequired, AccessDenied             string
	ConnectionFailed                                     string
}

func storageMessages(language Language) StorageMessages {
	switch language {
	case Chinese:
		return StorageMessages{
			S3Description: "S3 兼容对象存储", WebDAVDescription: "WebDAV 文件存储",
			Endpoint: "服务地址", AccessKey: "访问密钥 ID", SecretKey: "访问密钥", Bucket: "存储桶", Region: "区域",
			StartDirectory: "起始目录", StartPrefix: "起始前缀", VirtualHosted: "使用虚拟主机寻址", Insecure: "允许未加密的 HTTP",
			InvalidEndpoint: "请输入有效的 HTTP 或 HTTPS 服务地址，地址中不能包含凭据、查询参数或片段。",
			InvalidRoot:     "起始路径无效。", InvalidBucket: "请输入有效的存储桶名称。",
			MissingKeys: "请输入访问密钥 ID 和访问密钥。", HTTPSRequired: "请使用 HTTPS 服务地址，或明确允许未加密的 HTTP。",
			AccessDenied: "服务拒绝访问，请检查凭据和访问权限。", ConnectionFailed: "存储连接失败",
		}
	case TraditionalChinese:
		return StorageMessages{
			S3Description: "S3 相容物件儲存", WebDAVDescription: "WebDAV 檔案儲存",
			Endpoint: "服務位址", AccessKey: "存取金鑰 ID", SecretKey: "存取金鑰", Bucket: "儲存貯體", Region: "區域",
			StartDirectory: "起始目錄", StartPrefix: "起始前綴", VirtualHosted: "使用虛擬主機定址", Insecure: "允許未加密的 HTTP",
			InvalidEndpoint: "請輸入有效的 HTTP 或 HTTPS 服務位址，位址中不能包含憑證、查詢參數或片段。",
			InvalidRoot:     "起始路徑無效。", InvalidBucket: "請輸入有效的儲存貯體名稱。",
			MissingKeys: "請輸入存取金鑰 ID 和存取金鑰。", HTTPSRequired: "請使用 HTTPS 服務位址，或明確允許未加密的 HTTP。",
			AccessDenied: "服務拒絕存取，請檢查憑證和存取權限。", ConnectionFailed: "儲存連線失敗",
		}
	case Russian:
		return StorageMessages{
			S3Description: "Объектное хранилище, совместимое с S3", WebDAVDescription: "Файловое хранилище WebDAV",
			Endpoint: "Адрес сервиса", AccessKey: "Идентификатор ключа", SecretKey: "Секретный ключ", Bucket: "Бакет", Region: "Регион",
			StartDirectory: "Начальная папка", StartPrefix: "Начальный префикс", VirtualHosted: "Бакет в имени хоста", Insecure: "Разрешить незашифрованный HTTP",
			InvalidEndpoint: "Укажите корректный адрес HTTP или HTTPS без учётных данных, параметров запроса и фрагмента.",
			InvalidRoot:     "Недопустимый начальный путь.", InvalidBucket: "Укажите допустимое имя бакета.",
			MissingKeys: "Укажите идентификатор и секрет ключа доступа.", HTTPSRequired: "Используйте HTTPS или явно разрешите незашифрованный HTTP.",
			AccessDenied: "Доступ запрещён. Проверьте учётные данные и разрешения.", ConnectionFailed: "Не удалось подключиться к хранилищу",
		}
	default:
		return StorageMessages{
			S3Description: "S3-compatible object storage", WebDAVDescription: "WebDAV file storage",
			Endpoint: "Endpoint URL", AccessKey: "Access key ID", SecretKey: "Secret access key", Bucket: "Bucket", Region: "Region",
			StartDirectory: "Starting directory", StartPrefix: "Starting prefix", VirtualHosted: "Virtual-hosted addressing", Insecure: "Allow unencrypted HTTP",
			InvalidEndpoint: "Enter a valid HTTP or HTTPS endpoint without credentials, query parameters, or a fragment.",
			InvalidRoot:     "Enter a valid starting path.", InvalidBucket: "Enter a valid bucket name.",
			MissingKeys: "Enter an access key ID and secret access key.", HTTPSRequired: "Use an HTTPS endpoint or explicitly allow unencrypted HTTP.",
			AccessDenied: "Access denied. Check the credentials and permissions.", ConnectionFailed: "Storage connection failed",
		}
	}
}
