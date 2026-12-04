# EPSG Geodetic Parameter Dataset

The file `internal/registry/registry.tsv.gz` contains data derived from
the EPSG Geodetic Parameter Dataset, as distributed in the PROJ database
(`proj.db`). The version is recorded in the file header (`EPSG.VERSION`,
`EPSG.DATE`) and is returned by `registry.Metadata()`.

The EPSG Dataset is owned by the International Association of Oil & Gas
Producers (IOGP) and is used under the EPSG terms of use:
<https://epsg.org/terms-of-use.html>. The dataset is reproduced here in a
derived form (PROJ strings with explicit `+towgs84` datum terms); it is not
the official EPSG dataset, which is available at <https://epsg.org>.

The ESRI entries in the same file come from the Esri definitions shipped in
the PROJ database (`ESRI.VERSION` in the file header).
