package assets

import _ "embed"

// ThreeBundleGzip is a gzipped, minified, self-contained Three.js 0.186 bundle
// exposing window.FancunThree = { THREE, OrbitControls, RoomEnvironment, GLTFLoader, OBJLoader, STLLoader }.
//
//go:embed three_bundle.js.gz
var ThreeBundleGzip []byte

// MermaidGzip is a gzipped, minified offline mermaid.min.js bundle.
//
//go:embed mermaid.min.js.gz
var MermaidGzip []byte
