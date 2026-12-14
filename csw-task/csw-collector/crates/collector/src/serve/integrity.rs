//! 图位用图的文件核对：能不能完整打开、多大、是不是多帧。
//!
//! 为什么要工作台自己做（2026-12-15）：主编在 07 用自己的检查器逐帧「严格解码」，
//! 把 Instagram 的 HDR 照片（主图 + 一张半尺寸灰度增益图的双帧 JPEG，MPF 格式）判成
//! 「附帧截断」——12-03 r128 为此让工作台去「复取完整原文件」，12-13 r139 为此撤了一题，
//! 而那两批文件逐张核过都是完整的。机械检查在这里做一次、把结论写进包，主编不用再验。
//!
//! 查什么：文件尾是不是完整（JPEG 以 EOI 结束）、主帧能不能完整解码、MPF 索引里
//! 每一帧是否都落在文件内且首尾标记齐全。不查：附帧的像素内容、ICC。

use image::GenericImageView;

/// 一张图的核对结果。
#[derive(Debug, Clone, PartialEq)]
pub struct FileCheck {
    /// JPEG / PNG / WebP
    pub format: &'static str,
    pub width: u32,
    pub height: u32,
    /// 文件里的帧数。大于 1 是多帧 JPEG（HDR 增益图等），属正常
    pub frames: usize,
    /// 结束标记后面多出来的字节数。有些网站导出的图尾部带填充或附加数据，图本身是完整的
    pub trailing: usize,
}

/// 完整就给出格式、像素、帧数；打不开或被截断就说明原因。
pub fn check(bytes: &[u8]) -> Result<FileCheck, String> {
    let fmt = image::guess_format(bytes).map_err(|e| format!("认不出图片格式：{e}"))?;
    let (format, frames, trailing) = match fmt {
        image::ImageFormat::Jpeg => {
            let (frames, trailing) = jpeg_frames(bytes)?;
            ("JPEG", frames, trailing)
        }
        image::ImageFormat::Png => ("PNG", 1, 0),
        image::ImageFormat::WebP => ("WebP", 1, 0),
        other => return Err(format!("不是 JPEG / PNG / WebP：{other:?}")),
    };
    let img = image::load_from_memory(bytes).map_err(|e| format!("主帧解码失败：{e}"))?;
    let (width, height) = img.dimensions();
    Ok(FileCheck {
        format,
        width,
        height,
        frames,
        trailing,
    })
}

const SOI: [u8; 2] = [0xFF, 0xD8];
const EOI: [u8; 2] = [0xFF, 0xD9];

/// 结束标记后面允许多出来的字节：4 KiB 或文件的 1%，取大的。
/// 尾部带一点填充或附加数据的图是好图（丢掉它等于自己制造少图）；而下载到一半的文件，
/// 最后一个结束标记往往是 EXIF 缩略图的，离文件尾很远。
fn trailing_allowance(len: usize) -> usize {
    (len / 100).max(4096)
}

/// JPEG 的帧数与结束标记后多出来的字节数，同时核文件没被截断。
///
/// 没有 MPF 索引的普通 JPEG：最后一个 EOI 要在文件尾附近。有 MPF 索引的：索引里每一帧都要
/// 落在文件内、以 SOI 开头、以 EOI 结尾。
fn jpeg_frames(b: &[u8]) -> Result<(usize, usize), String> {
    if !b.starts_with(&SOI) {
        return Err("不以 JPEG 起始标记开头".into());
    }
    let end = b
        .windows(2)
        .rposition(|w| w == EOI)
        .map(|p| p + 2)
        .ok_or("没有 JPEG 结束标记，下载被截断")?;
    let trailing = b.len() - end;
    if trailing > trailing_allowance(b.len()) {
        return Err(format!(
            "最后一个 JPEG 结束标记离文件尾还有 {trailing} 字节，下载可能被截断"
        ));
    }
    let Some(entries) = mpf_entries(b) else {
        return Ok((1, trailing));
    };
    for (i, (start, size)) in entries.iter().enumerate() {
        let end = start
            .checked_add(*size)
            .filter(|e| *e <= b.len())
            .ok_or_else(|| format!("第 {} 帧超出文件范围，文件被截断", i + 1))?;
        let frame = &b[*start..end];
        if *size < 4 || !frame.starts_with(&SOI) || !frame.ends_with(&EOI) {
            return Err(format!("第 {} 帧首尾标记不全", i + 1));
        }
    }
    Ok((entries.len().max(1), trailing))
}

/// 读 APP2 里的 MPF 索引：每一帧的（文件内起点，长度）。没有 MPF 段或读不懂就是 `None`
/// ——读不懂不算坏图，按普通 JPEG 处理。
fn mpf_entries(b: &[u8]) -> Option<Vec<(usize, usize)>> {
    let mut i = 2;
    while i + 4 <= b.len() && b[i] == 0xFF {
        let marker = b[i + 1];
        if marker == 0xDA {
            return None; // 进了图像数据，前面没有 MPF 段
        }
        let len = u16::from_be_bytes([b[i + 2], b[i + 3]]) as usize;
        let seg = b.get(i + 4..i + 2 + len)?;
        if marker == 0xE2 && seg.starts_with(b"MPF\0") {
            return parse_mpf(&seg[4..], i + 8);
        }
        i += 2 + len;
    }
    None
}

/// `tiff` 是 MPF 段里从字节序标记开始的部分，`base` 是它在文件里的位置（帧偏移从这里算）。
fn parse_mpf(tiff: &[u8], base: usize) -> Option<Vec<(usize, usize)>> {
    let le = match tiff.get(..2)? {
        b"II" => true,
        b"MM" => false,
        _ => return None,
    };
    let u16_at = |o: usize| -> Option<usize> {
        let s: [u8; 2] = tiff.get(o..o + 2)?.try_into().ok()?;
        Some(if le {
            u16::from_le_bytes(s)
        } else {
            u16::from_be_bytes(s)
        } as usize)
    };
    let u32_at = |o: usize| -> Option<usize> {
        let s: [u8; 4] = tiff.get(o..o + 4)?.try_into().ok()?;
        Some(if le {
            u32::from_le_bytes(s)
        } else {
            u32::from_be_bytes(s)
        } as usize)
    };
    let ifd = u32_at(4)?;
    let count = u16_at(ifd)?;
    for k in 0..count {
        let e = ifd + 2 + 12 * k;
        // 0xB002 = MP Entry：每帧 16 字节（属性 4、长度 4、偏移 4、依赖 2+2）
        if u16_at(e)? == 0xB002 {
            let bytes = u32_at(e + 4)?;
            let at = u32_at(e + 8)?;
            let mut out = Vec::new();
            for j in 0..bytes / 16 {
                let size = u32_at(at + 16 * j + 4)?;
                let off = u32_at(at + 16 * j + 8)?;
                // 第一帧偏移为 0（就是文件开头），其余相对 MPF 的字节序标记
                out.push((if off == 0 { 0 } else { base + off }, size));
            }
            return Some(out);
        }
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;

    fn jpeg(w: u32, h: u32, shade: u8) -> Vec<u8> {
        let img = image::RgbImage::from_fn(w, h, |x, y| {
            image::Rgb([shade, (x % 251) as u8, (y % 241) as u8])
        });
        let mut b = Vec::new();
        image::DynamicImage::ImageRgb8(img)
            .write_to(&mut std::io::Cursor::new(&mut b), image::ImageFormat::Jpeg)
            .unwrap();
        b
    }

    /// 压不小的图：像素是伪随机的，文件有几十 KB，够测「离文件尾很远」。
    fn noisy_jpeg(w: u32, h: u32) -> Vec<u8> {
        let mut x: u32 = 0x9E37_79B9;
        let img = image::RgbImage::from_fn(w, h, |_, _| {
            x ^= x << 13;
            x ^= x >> 17;
            x ^= x << 5;
            image::Rgb([x as u8, (x >> 8) as u8, (x >> 16) as u8])
        });
        let mut b = Vec::new();
        image::DynamicImage::ImageRgb8(img)
            .write_to(&mut std::io::Cursor::new(&mut b), image::ImageFormat::Jpeg)
            .unwrap();
        b
    }

    /// 主图 + 附帧，主图里插一个指向两帧的 MPF 段（小端），和 Instagram HDR 图同一结构。
    fn mpf_jpeg(primary: &[u8], secondary: &[u8]) -> Vec<u8> {
        // 段体：'MPF\0' + TIFF 头 8 + IFD（1 项：2 + 12 + 4）+ 两个 MP Entry 32
        let tiff_len = 8 + 2 + 12 + 4 + 32;
        let seg_len = 2 + 4 + tiff_len; // 长度字段自身 2 + 'MPF\0' 4 + tiff
        let total_primary = primary.len() + 2 + seg_len;
        let base = 2 + 2 + 2 + 4; // SOI + 标记 + 长度 + 'MPF\0'：TIFF 头在文件里的位置
        let mut tiff = Vec::new();
        tiff.extend_from_slice(b"II\x2A\x00");
        tiff.extend_from_slice(&8u32.to_le_bytes());
        tiff.extend_from_slice(&1u16.to_le_bytes());
        tiff.extend_from_slice(&0xB002u16.to_le_bytes());
        tiff.extend_from_slice(&7u16.to_le_bytes());
        tiff.extend_from_slice(&32u32.to_le_bytes());
        tiff.extend_from_slice(&26u32.to_le_bytes()); // 两个 entry 紧跟 IFD
        tiff.extend_from_slice(&0u32.to_le_bytes());
        for (size, off) in [
            (total_primary as u32, 0u32),
            (secondary.len() as u32, (total_primary - base) as u32),
        ] {
            tiff.extend_from_slice(&0u32.to_le_bytes());
            tiff.extend_from_slice(&size.to_le_bytes());
            tiff.extend_from_slice(&off.to_le_bytes());
            tiff.extend_from_slice(&0u32.to_le_bytes());
        }
        assert_eq!(tiff.len(), tiff_len);
        let mut out = Vec::new();
        out.extend_from_slice(&primary[..2]);
        out.extend_from_slice(&[0xFF, 0xE2]);
        out.extend_from_slice(&(seg_len as u16).to_be_bytes());
        out.extend_from_slice(b"MPF\0");
        out.extend_from_slice(&tiff);
        out.extend_from_slice(&primary[2..]);
        assert_eq!(out.len(), total_primary);
        out.extend_from_slice(secondary);
        out
    }

    #[test]
    fn plain_jpeg_passes() {
        let c = check(&jpeg(64, 48, 10)).unwrap();
        assert_eq!((c.format, c.width, c.height, c.frames), ("JPEG", 64, 48, 1));
        assert_eq!(c.trailing, 0);
    }

    /// 尾部多出一点字节的图是好图：通过，并记下多了多少。
    #[test]
    fn trailing_bytes_are_tolerated() {
        let mut b = jpeg(64, 48, 10);
        b.extend_from_slice(&[0u8; 300]);
        let c = check(&b).unwrap();
        assert_eq!((c.frames, c.trailing), (1, 300));
    }

    /// 下载到一半、但前面的 EXIF 缩略图带着结束标记：照样判截断。
    #[test]
    fn early_end_marker_does_not_hide_truncation() {
        let whole = noisy_jpeg(640, 480);
        assert!(
            whole.len() > 12_000,
            "样本要比容许的尾部长得多：{}",
            whole.len()
        );
        let mut b = Vec::new();
        b.extend_from_slice(&whole[..2]);
        b.extend_from_slice(&[0xFF, 0xE1, 0x00, 0x06, 0xFF, 0xD8, 0xFF, 0xD9]); // APP1 里一个假缩略图
        b.extend_from_slice(&whole[2..whole.len() - 6000]);
        assert!(check(&b).unwrap_err().contains("截断"));
    }

    /// 双帧 JPEG（HDR 增益图）是正常文件：通过，并报出两帧。
    #[test]
    fn two_frame_mpf_jpeg_passes() {
        let b = mpf_jpeg(&jpeg(64, 48, 10), &jpeg(32, 24, 200));
        let c = check(&b).unwrap();
        assert_eq!((c.width, c.height, c.frames), (64, 48, 2));
    }

    /// 下载到一半的文件：不通过，原因说得出来。
    #[test]
    fn truncated_files_fail() {
        let whole = jpeg(64, 48, 10);
        let whole_big = noisy_jpeg(640, 480);
        let e = check(&whole_big[..whole_big.len() * 6 / 10]).unwrap_err();
        assert!(e.contains("截断"), "{e}");

        // 附帧被截掉一半：MPF 索引对不上
        let two = mpf_jpeg(&whole, &jpeg(32, 24, 200));
        let cut = &two[..two.len() - 100];
        assert!(check(cut).is_err());
        // 截断后碰巧以 EOI 结尾，也要靠索引查出来
        let mut fake = cut.to_vec();
        fake.extend_from_slice(&EOI);
        let e = check(&fake).unwrap_err();
        assert!(e.contains("帧"), "{e}");
    }

    /// 拿真实文件验：`INTEGRITY_SAMPLE_DIR=<目录> cargo test -p csw-collector -- --ignored real_samples --nocapture`。
    /// 目录里每个文件打印一行结果；有打不开的就失败。样本不进仓库（多是品牌照片）。
    #[test]
    #[ignore = "需要 INTEGRITY_SAMPLE_DIR 指向一个放了图片的目录"]
    fn real_samples() {
        let dir = std::env::var("INTEGRITY_SAMPLE_DIR").expect("INTEGRITY_SAMPLE_DIR");
        let mut bad = 0;
        let mut paths: Vec<_> = std::fs::read_dir(dir)
            .unwrap()
            .map(|e| e.unwrap().path())
            .collect();
        paths.sort();
        for p in paths {
            let r = check(&std::fs::read(&p).unwrap());
            println!("{} -> {r:?}", p.file_name().unwrap().to_string_lossy());
            bad += usize::from(r.is_err());
        }
        assert_eq!(bad, 0);
    }

    #[test]
    fn non_images_fail() {
        assert!(check(b"<html>not an image</html>").is_err());
        assert!(check(&[]).is_err());
    }

    /// MPF 段读不懂不算坏图：按普通 JPEG 处理。
    #[test]
    fn unreadable_mpf_is_not_a_failure() {
        let p = jpeg(64, 48, 10);
        let mut b = Vec::new();
        b.extend_from_slice(&p[..2]);
        b.extend_from_slice(&[0xFF, 0xE2, 0x00, 0x08]);
        b.extend_from_slice(b"MPF\0??");
        b.extend_from_slice(&p[2..]);
        assert_eq!(check(&b).unwrap().frames, 1);
    }
}
