// Copyright Contributors to the kubeadp project

use std::path::{Component, Path, PathBuf};

use serde::{Deserialize, Serialize};

use crate::core::crypto;

pub const DEFAULT_MAX_ARCHIVE_BYTES: usize = 10 * 1024 * 1024;
pub const DEFAULT_MAX_ARCHIVE_FILES: usize = 500;
pub const DEFAULT_MAX_ARCHIVE_FILE_BYTES: usize = 2 * 1024 * 1024;

#[derive(Debug, Clone, Copy)]
pub struct ArchiveCaps {
    pub max_total_bytes: usize,
    pub max_files: usize,
    pub max_file_bytes: usize,
}

impl Default for ArchiveCaps {
    fn default() -> Self {
        Self {
            max_total_bytes: DEFAULT_MAX_ARCHIVE_BYTES,
            max_files: DEFAULT_MAX_ARCHIVE_FILES,
            max_file_bytes: DEFAULT_MAX_ARCHIVE_FILE_BYTES,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ArchiveEntryMeta {
    pub path: String,
    pub size: usize,
    pub sha256: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct FetchManifest {
    pub dest: String,
    pub files: Vec<ArchiveEntryMeta>,
    pub omitted_masked: Vec<String>,
    pub total_bytes: usize,
}

#[derive(Debug)]
pub struct BuiltArchive {
    pub tar_bytes: Vec<u8>,
    pub omitted_masked: Vec<String>,
    pub total_bytes: usize,
    pub file_count: usize,
}

/// Returns true if the relative path is a secret file that must be masked/omitted.
pub fn is_masked_secret_path(rel: &str) -> bool {
    let name = Path::new(rel)
        .file_name()
        .and_then(|n| n.to_str())
        .unwrap_or(rel);
    name == ".env"
        || name.starts_with(".env.")
        || name.ends_with(".pem")
        || name.ends_with(".key")
        || name.ends_with(".p12")
        || name.ends_with(".pfx")
        || name.starts_with("id_rsa")
        || name.starts_with("id_ed25519")
        || name == "credentials.json"
        || name == ".npmrc"
        || name == ".netrc"
}

/// Validates a relative path, rejecting empty, absolute, or `..` traversal components.
pub fn validate_rel_path(rel: &str) -> Result<PathBuf, String> {
    let p = Path::new(rel);
    if p.is_absolute() {
        return Err(format!("path traversal rejected: absolute path '{rel}'"));
    }
    let mut clean = PathBuf::new();
    for comp in p.components() {
        match comp {
            Component::Normal(c) => clean.push(c),
            Component::CurDir => {}
            Component::ParentDir | Component::RootDir | Component::Prefix(_) => {
                return Err(format!("path traversal rejected: '{rel}'"));
            }
        }
    }
    if clean.as_os_str().is_empty() {
        return Err("empty relative path rejected".to_string());
    }
    Ok(clean)
}

/// Builds an uncompressed ustar tar archive of `paths` (or the whole worktree minus `.git`
/// when `paths` is empty) under `worktree_root`, enforcing caps, traversal/symlink rejection,
/// and secret-file masking.
pub fn build_worktree_archive(
    worktree_root: &Path,
    paths: &[String],
    caps: ArchiveCaps,
) -> Result<BuiltArchive, String> {
    let mut targets: Vec<PathBuf> = Vec::new();
    if paths.is_empty() {
        collect_dir(worktree_root, Path::new(""), &mut targets)?;
    } else {
        for raw in paths {
            let rel = validate_rel_path(raw)?;
            if rel.components().any(|c| c.as_os_str() == ".git") {
                return Err(format!("'.git' path rejected: '{}'", rel.display()));
            }
            // Reject symlinks on any intermediate component, not just the leaf.
            let mut prefix = worktree_root.to_path_buf();
            for comp in rel.components() {
                prefix.push(comp);
                let comp_meta = std::fs::symlink_metadata(&prefix)
                    .map_err(|e| format!("cannot stat '{}': {e}", rel.display()))?;
                if comp_meta.file_type().is_symlink() {
                    return Err(format!("symlink rejected: '{}'", rel.display()));
                }
            }
            let full = worktree_root.join(&rel);
            let meta = std::fs::symlink_metadata(&full)
                .map_err(|e| format!("cannot stat '{}': {e}", rel.display()))?;
            if meta.is_dir() {
                collect_dir(worktree_root, &rel, &mut targets)?;
            } else if meta.is_file() {
                targets.push(rel);
            }
        }
    }

    targets.sort();
    targets.dedup();

    let mut tar_bytes = Vec::new();
    let mut omitted_masked = Vec::new();
    let mut total_bytes: usize = 0;
    let mut file_count: usize = 0;

    for rel in targets {
        let rel_str = rel.to_string_lossy().replace('\\', "/");
        if is_masked_secret_path(&rel_str) {
            omitted_masked.push(rel_str);
            continue;
        }
        file_count += 1;
        if file_count > caps.max_files {
            return Err(format!(
                "archive cap exceeded: max_files ({}) reached",
                caps.max_files
            ));
        }
        let full = worktree_root.join(&rel);
        let meta = std::fs::symlink_metadata(&full)
            .map_err(|e| format!("cannot stat '{rel_str}': {e}"))?;
        if meta.file_type().is_symlink() {
            return Err(format!("symlink rejected: '{rel_str}'"));
        }
        if meta.len() > caps.max_file_bytes as u64 {
            return Err(format!(
                "archive cap exceeded: '{rel_str}' ({} bytes) exceeds max_file_bytes ({})",
                meta.len(),
                caps.max_file_bytes
            ));
        }
        let data = std::fs::read(&full).map_err(|e| format!("cannot read '{rel_str}': {e}"))?;
        if data.len() > caps.max_file_bytes {
            return Err(format!(
                "archive cap exceeded: '{rel_str}' ({} bytes) exceeds max_file_bytes ({})",
                data.len(),
                caps.max_file_bytes
            ));
        }
        total_bytes = total_bytes
            .checked_add(data.len())
            .ok_or_else(|| "archive cap exceeded: total_bytes overflow".to_string())?;
        if total_bytes > caps.max_total_bytes {
            return Err(format!(
                "archive cap exceeded: max_total_bytes ({}) reached",
                caps.max_total_bytes
            ));
        }
        write_tar_entry(&mut tar_bytes, &rel_str, &data)?;
    }

    // Two 512-byte zero blocks mark EOF.
    tar_bytes.resize(tar_bytes.len() + 1024, 0);

    Ok(BuiltArchive {
        tar_bytes,
        omitted_masked,
        total_bytes,
        file_count,
    })
}

fn collect_dir(root: &Path, rel_dir: &Path, out: &mut Vec<PathBuf>) -> Result<(), String> {
    let full_dir = root.join(rel_dir);
    let entries = std::fs::read_dir(&full_dir)
        .map_err(|e| format!("cannot read dir '{}': {e}", rel_dir.display()))?;
    for entry in entries {
        let entry = entry.map_err(|e| e.to_string())?;
        let name = entry.file_name();
        if name == ".git" {
            continue;
        }
        let rel = if rel_dir.as_os_str().is_empty() {
            PathBuf::from(&name)
        } else {
            rel_dir.join(&name)
        };
        let meta = std::fs::symlink_metadata(root.join(&rel))
            .map_err(|e| format!("cannot stat '{}': {e}", rel.display()))?;
        if meta.file_type().is_symlink() {
            return Err(format!("symlink rejected: '{}'", rel.display()));
        }
        if meta.is_dir() {
            collect_dir(root, &rel, out)?;
        } else if meta.is_file() {
            out.push(rel);
        }
    }
    Ok(())
}

fn write_tar_entry(out: &mut Vec<u8>, name: &str, data: &[u8]) -> Result<(), String> {
    let name_bytes = name.as_bytes();
    if name_bytes.len() > 100 {
        return Err(format!(
            "archive path exceeds 100-byte ustar limit: '{name}'"
        ));
    }
    let mut header = [0u8; 512];
    header[..name_bytes.len()].copy_from_slice(name_bytes);
    header[100..108].copy_from_slice(b"0000644\0");
    header[108..116].copy_from_slice(b"0000000\0");
    header[116..124].copy_from_slice(b"0000000\0");
    let size_str = format!("{:011o}\0", data.len());
    header[124..136].copy_from_slice(size_str.as_bytes());
    header[136..148].copy_from_slice(b"00000000000\0");
    header[148..156].copy_from_slice(b"        ");
    header[156] = b'0';
    header[257..263].copy_from_slice(b"ustar\0");
    header[263..265].copy_from_slice(b"00");
    let cksum: u32 = header.iter().map(|&b| b as u32).sum();
    let cksum_str = format!("{:06o}\0 ", cksum);
    header[148..156].copy_from_slice(cksum_str.as_bytes());
    out.extend_from_slice(&header);
    out.extend_from_slice(data);
    let rem = data.len() % 512;
    if rem != 0 {
        out.resize(out.len() + (512 - rem), 0);
    }
    Ok(())
}

/// Safely extracts a ustar tar archive into `dest_dir`, refusing absolute paths, `..`,
/// symlinks, hardlinks, device files, and any write outside `dest_dir`.
pub fn extract_tar_safely(
    tar_bytes: &[u8],
    dest_dir: &Path,
    max_extracted_bytes: usize,
    omitted_masked: Vec<String>,
) -> Result<FetchManifest, String> {
    std::fs::create_dir_all(dest_dir)
        .map_err(|e| format!("cannot create staging dir '{}': {e}", dest_dir.display()))?;
    let mut offset = 0usize;
    let mut total_bytes = 0usize;
    let mut files = Vec::new();

    while offset + 512 <= tar_bytes.len() {
        let header = &tar_bytes[offset..offset + 512];
        offset += 512;
        if header.iter().all(|&b| b == 0) {
            break;
        }
        let typeflag = header[156];
        if typeflag != b'0' && typeflag != 0 {
            return Err(format!(
                "unsafe tar entry type '{}' rejected (symlinks/devices forbidden)",
                typeflag as char
            ));
        }
        let raw_name = std::str::from_utf8(&header[..100])
            .map_err(|_| "invalid utf-8 tar entry name".to_string())?
            .trim_end_matches('\0');
        let rel = validate_rel_path(raw_name)?;
        let size_str = std::str::from_utf8(&header[124..136])
            .map_err(|_| "invalid tar size".to_string())?
            .trim_end_matches(['\0', ' ']);
        let size = usize::from_str_radix(size_str, 8)
            .map_err(|_| format!("invalid octal tar size '{size_str}'"))?;
        if offset + size > tar_bytes.len() {
            return Err("truncated tar archive".to_string());
        }
        total_bytes = total_bytes
            .checked_add(size)
            .ok_or_else(|| "extracted size overflow".to_string())?;
        if total_bytes > max_extracted_bytes {
            return Err(format!(
                "extraction cap exceeded: max_extracted_bytes ({max_extracted_bytes}) reached"
            ));
        }
        let data = &tar_bytes[offset..offset + size];
        let padded = size.div_ceil(512) * 512;
        offset = offset.saturating_add(padded);

        let target = dest_dir.join(&rel);
        if let Some(parent) = target.parent() {
            std::fs::create_dir_all(parent)
                .map_err(|e| format!("cannot create parent dir: {e}"))?;
        }
        std::fs::write(&target, data)
            .map_err(|e| format!("cannot write '{}': {e}", target.display()))?;
        let digest = crypto::sha256(data);
        let sha_hex: String = digest.iter().map(|b| format!("{b:02x}")).collect();
        files.push(ArchiveEntryMeta {
            path: rel.to_string_lossy().replace('\\', "/"),
            size,
            sha256: sha_hex,
        });
    }

    Ok(FetchManifest {
        dest: dest_dir.to_string_lossy().to_string(),
        files,
        omitted_masked,
        total_bytes,
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_archive_rejects_traversal_and_symlink_and_masks_secrets() {
        let dir = std::env::temp_dir().join(format!("kubeadp-arch-test-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        std::fs::write(dir.join("hello.txt"), b"hello world").unwrap();
        std::fs::write(dir.join(".env"), b"SECRET=123").unwrap();

        let built = build_worktree_archive(&dir, &[], ArchiveCaps::default()).unwrap();
        assert_eq!(built.file_count, 1);
        assert_eq!(built.omitted_masked, vec![".env".to_string()]);

        let err =
            build_worktree_archive(&dir, &["../etc/passwd".to_string()], ArchiveCaps::default())
                .unwrap_err();
        assert!(err.contains("traversal"), "got: {err}");

        #[cfg(unix)]
        {
            std::os::unix::fs::symlink("/etc/passwd", dir.join("link.txt")).unwrap();
            let err =
                build_worktree_archive(&dir, &["link.txt".to_string()], ArchiveCaps::default())
                    .unwrap_err();
            assert!(err.contains("symlink"), "got: {err}");
        }

        let staging = dir.join("staging");
        let manifest = extract_tar_safely(
            &built.tar_bytes,
            &staging,
            1024 * 1024,
            built.omitted_masked,
        )
        .unwrap();
        assert_eq!(manifest.files.len(), 1);
        assert_eq!(manifest.files[0].path, "hello.txt");
        assert_eq!(manifest.files[0].size, 11);
        assert_eq!(manifest.omitted_masked, vec![".env".to_string()]);
        assert_eq!(
            std::fs::read(staging.join("hello.txt")).unwrap(),
            b"hello world"
        );
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn test_archive_enforces_caps() {
        let dir = std::env::temp_dir().join(format!("kubeadp-cap-test-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        std::fs::write(dir.join("big.txt"), vec![b'a'; 100]).unwrap();
        let err = build_worktree_archive(
            &dir,
            &[],
            ArchiveCaps {
                max_total_bytes: 50,
                max_files: 10,
                max_file_bytes: 200,
            },
        )
        .unwrap_err();
        assert!(err.contains("max_total_bytes"), "got: {err}");
        let _ = std::fs::remove_dir_all(&dir);
    }
}
