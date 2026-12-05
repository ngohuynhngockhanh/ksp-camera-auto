---
id: xem-lai
title: "Xem lại, cắt và tải video"
section: cameras
order: 10
keywords: [xem lại, playback, timeline, bản ghi, cắt video, tải mp4, qr, ezviz, thẻ nhớ, cổng 8000]
ui: "#review"
covers: ["#review", "/api/recordings", "/api/playback", "/api/playback-token", "/api/export-progress"]
related: [kho-camera, bao-tri-thiet-bi]
---
## Mục đích

Trang **Xem lại** tìm bản ghi trên camera hoặc đầu ghi, phát theo timeline,
chọn đoạn cần cắt và tải MP4 về máy.

## Cách dùng

1. Chọn camera, kênh và khoảng thời gian cần xem.
2. Tải timeline rồi bấm vào đoạn có bản ghi để phát.
3. Kéo hai mốc đầu/cuối để chọn đoạn cắt; dùng tải nhanh cho các đoạn ngắn.
4. Theo dõi thanh tiến trình xuất file hoặc tạo QR để tải bằng điện thoại.

## Lưu ý

- Khoảng tìm kiếm lớn hoặc đầu ghi nhiều kênh có thể phản hồi chậm.
- Tải nhanh phù hợp nhất với clip khoảng 5 phút và bị giới hạn tối đa 20 phút.

## Camera EZVIZ / Hikvision dùng thẻ nhớ (cổng 8000)

- Camera EZVIZ (ví dụ dòng `CS-H6c`) và camera Hikvision kết nối qua cổng `8000`
  được tìm bản ghi thẻ nhớ và phát lại trực tiếp qua cổng `8000`, không cần RTSP.
- Video được tải từ thẻ nhớ nhanh khoảng 8 lần thời gian thực và đóng gói thành
  MP4 (H.265 `hvc1` hoặc H.264 `avc1`, kèm âm thanh AAC) phát được ngay trên trình duyệt.
- Tải **gốc** trả về file IMKH (MPEG-PS) đúng khoảng thời gian đã chọn; mở bằng VLC
  hoặc phần mềm xem của Hikvision.
- Mốc giờ trên timeline là giờ của camera. Nếu bản ghi lệch giờ, hãy đồng bộ giờ
  camera trong mục bảo trì thiết bị.
