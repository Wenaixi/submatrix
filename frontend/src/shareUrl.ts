// 分享链接绝对化：后端在拿不到外部基址时可能给出相对路径（/share/<id>），
// 而复制出去的链接必须在别的设备上也能打开，因此统一用当前 origin 补全。
//
// 后端已优先用请求的 canonical 基址构造绝对链接（app/shares_api.go），
// 这里只是最后一道兜底，两处分享入口共用同一实现，避免一处补全一处漏。
export function absoluteShareURL(link: string): string {
  if (!link) return '';
  try {
    return new URL(link, window.location.origin).href;
  } catch {
    return link;
  }
}
