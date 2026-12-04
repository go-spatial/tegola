// Field definitions.
//
// Ported from GDAL ogr/ogrsf_frmts/openfilegdb/filegdbtable.h and the
// field part of ogropenfilegdblayer.cpp (BuildLayerDefinition).
// Original author: Even Rouault.
// Copyright (c) 2014, Even Rouault <even dot rouault at spatialys.com>
// Licensed under the MIT licence; see LICENSE.

package fgdb

import "fmt"

// FieldType is the type of a column as stored in the .gdbtable.
type FieldType uint8

// Field types, with the numeric values used by the format.
const (
	FieldInt16              FieldType = 0
	FieldInt32              FieldType = 1
	FieldFloat32            FieldType = 2
	FieldFloat64            FieldType = 3
	FieldString             FieldType = 4
	FieldDateTime           FieldType = 5
	FieldObjectID           FieldType = 6
	FieldGeometry           FieldType = 7
	FieldBinary             FieldType = 8
	FieldRaster             FieldType = 9
	FieldGUID               FieldType = 10
	FieldGlobalID           FieldType = 11
	FieldXML                FieldType = 12
	FieldInt64              FieldType = 13
	FieldDate               FieldType = 14
	FieldTime               FieldType = 15
	FieldDateTimeWithOffset FieldType = 16
)

var fieldTypeNames = [...]string{
	"Int16", "Int32", "Float32", "Float64", "String", "DateTime", "ObjectID",
	"Geometry", "Binary", "Raster", "GUID", "GlobalID", "XML", "Int64",
	"Date", "Time", "DateTimeWithOffset",
}

func (t FieldType) String() string {
	if int(t) < len(fieldTypeNames) {
		return fieldTypeNames[t]
	}
	return fmt.Sprintf("FieldType(%d)", int(t))
}

// RasterKind says how a raster column stores its values.
type RasterKind uint8

// Raster column kinds.
const (
	RasterExternal RasterKind = 0 // value is a path (string)
	RasterManaged  RasterKind = 1 // value is an int32 key
	RasterInline   RasterKind = 2 // value is a blob ([]byte)
)

// Field describes one column.
type Field struct {
	Name     string
	Alias    string
	Type     FieldType
	Width    int // maximum string width as stored (0 for other types)
	Nullable bool
	Required bool
	Editable bool

	// Default is the default value from the .gdbtable header, typed like
	// row values (int16, int32, int64, float32, float64, string,
	// time.Time), or nil when there is none.
	Default any

	// DefaultString is the default value as OGR reports it (SQL literal
	// for strings and dates, the XML definition's value for numbers,
	// FILEGEODATABASE_SHAPE_AREA or FILEGEODATABASE_SHAPE_LENGTH for the
	// area and length columns), or "" when OGR reports none.
	DefaultString string

	// Domain is the attribute domain name from the XML definition.
	Domain string

	// HighPrecision is set for DateTime columns whose XML definition
	// declares millisecond precision.
	HighPrecision bool

	// Geometry and raster columns only.
	Geom *GeomInfo

	// Raster columns only.
	RasterKind       RasterKind
	RasterColumnName string

	index *indexDef
}

// GeomInfo holds what the header of a geometry (or raster) column stores.
type GeomInfo struct {
	WKT                    string // spatial reference as stored
	XOrigin, YOrigin       float64
	XYScale                float64
	MOrigin, MScale        float64
	ZOrigin, ZScale        float64
	XYTolerance            float64
	MTolerance, ZTolerance float64
	HasMOriginScale        bool
	HasZOriginScale        bool
	XMin, YMin, XMax, YMax float64
	ZMin, ZMax             float64
	MMin, MMax             float64
	GridResolution         []float64 // spatial index grid sizes
}
