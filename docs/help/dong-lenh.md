---
id: dong-lenh
title: "Tham số dòng lệnh"
section: admin
order: 20
keywords: [dòng lệnh, cli, flag, tham số, triển khai, cổng, addr, phiên bản, version, hash mật khẩu, import shinobi, static binary, arm]
ui: ""
covers: []
related: [nhap-shinobi, cau-hinh-yaml]
---
## Mục đích

kspcam là một **chương trình độc lập** (không cần cài thêm thư viện ngoài),
chạy bằng dòng lệnh. Bài này liệt kê các tham số dòng lệnh của `kspcam` dành cho
người vận hành.

## Cách dùng

Chạy chương trình:

```bash
./kspcam --config config.yaml --addr 0.0.0.0:2028
```

Các tham số dòng lệnh:

| Tham số | Mặc định | Ý nghĩa |
|---|---|---|
| `--config` | `config.yaml` | Đường dẫn file cấu hình. |
| `--addr` | (theo config) | Ghi đè địa chỉ:cổng lắng nghe, ví dụ `:2028` hoặc `0.0.0.0:2028`. |
| `--version` | — | In phiên bản rồi thoát. |
| `--hash-password` | — | In ra hash bcrypt của mật khẩu đăng nhập web truyền vào, dùng để dán vào `config.yaml`, rồi thoát. |
| `--import-shinobi` | — | Đường dẫn file JSON monitor Shinobi; nhập thẳng vào file camera rồi thoát (không chạy web). |
| `--import-hik-port` | `80` | Cổng cấu hình gán cho camera Hikvision khi dùng `--import-shinobi`. |
| `--import-dahua-port` | `37777` | Cổng cấu hình gán cho camera Dahua/KBVision khi dùng `--import-shinobi`. |

Ví dụ tạo hash mật khẩu mới:

```bash
./kspcam --hash-password "matkhaumoi"
```

Ví dụ nhập camera từ Shinobi mà không cần mở giao diện web (xem thêm bài
[Nhập từ Shinobi](#help/nhap-shinobi)):

```bash
./kspcam --import-shinobi monitors.json --import-hik-port 80 --import-dahua-port 37777
```

## Lưu ý

- Cổng lắng nghe mặc định là **`:2028`**; đổi bằng `--addr` hoặc trong
  `config.yaml`.
- Chương trình đã được tích hợp sẵn trên thiết bị; nếu cần cập nhật phiên bản
  mới qua OTA, vui lòng liên hệ Công ty Cổ phần iNut (iNut JSC) để được hỗ trợ.
- `--import-shinobi` chỉ ghi vào file camera rồi thoát, **không khởi động**
  giao diện web trong lần chạy đó.

## Sự cố thường gặp

- Chạy `./kspcam` báo lỗi đọc `config.yaml` → kiểm tra đường dẫn truyền vào
  `--config`, hoặc tạo file cấu hình từ `config.example.yaml`.
- Đổi mật khẩu đăng nhập web nhưng đăng nhập không được → phải dùng đúng hash
  in ra từ `--hash-password`, dán vào đúng trường mật khẩu trong
  `config.yaml`, sai định dạng sẽ không đăng nhập được.
