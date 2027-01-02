//! Embeds v2's migration files, `internal/migrate/sql/NNNN_name.sql`, so v2
//! and v3 always run the same SQL: a migration is added once, in that folder,
//! and both pick it up.

use std::fmt::Write as _;
use std::path::PathBuf;

fn main() {
    let manifest = PathBuf::from(std::env::var_os("CARGO_MANIFEST_DIR").unwrap_or_default());
    let dir = manifest.join("../../../internal/migrate/sql");
    println!("cargo::rerun-if-changed={}", dir.display());

    let mut files: Vec<(u32, String, PathBuf)> = Vec::new();
    let entries = match std::fs::read_dir(&dir) {
        Ok(e) => e,
        Err(e) => {
            println!("cargo::error=cannot read {}: {e}", dir.display());
            return;
        }
    };
    for entry in entries.flatten() {
        let path = entry.path();
        let Some(file) = path.file_name().and_then(|n| n.to_str()).map(str::to_owned) else {
            continue;
        };
        let Some(base) = file.strip_suffix(".sql") else {
            continue;
        };
        let Some((prefix, name)) = base.split_once('_') else {
            println!("cargo::error=migration {file:?} must be named <version>_<name>.sql");
            return;
        };
        let Ok(version) = prefix.parse::<u32>() else {
            println!("cargo::error=migration {file:?} has a non-numeric version prefix");
            return;
        };
        let Ok(abs) = path.canonicalize() else { continue };
        files.push((version, name.to_owned(), abs));
    }
    files.sort();

    let mut out = String::from(
        "/// v2's SQL migrations, in version order.\npub(crate) static SQL_FILES: &[(u32, &str, &str)] = &[\n",
    );
    for (version, name, path) in &files {
        let _ = writeln!(
            out,
            "    ({version}, {name:?}, include_str!({:?})),",
            path.display().to_string()
        );
    }
    out.push_str("];\n");

    let dest = PathBuf::from(std::env::var_os("OUT_DIR").unwrap_or_default()).join("migrations.rs");
    if let Err(e) = std::fs::write(&dest, out) {
        println!("cargo::error=cannot write {}: {e}", dest.display());
    }
}
