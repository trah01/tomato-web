const SVG_NS = "http://www.w3.org/2000/svg";

function svgNode(tag, attrs) {
  const n = document.createElementNS(SVG_NS, tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v != null) n.setAttribute(k, String(v));
  }
  return n;
}

function makeSvg(size, viewBox, children) {
  const s = svgNode("svg", { viewBox, width: size, height: size, fill: "none", "aria-hidden": "true" });
  for (const c of children) if (c) s.appendChild(c);
  return s;
}

function strokeIcon(paths, size = 15, sw = 1.35, vb = "0 0 16 16") {
  return makeSvg(size, vb, paths.map(d => svgNode("path", {
    d, stroke: "currentColor", "stroke-width": sw, "stroke-linecap": "round", "stroke-linejoin": "round",
  })));
}

const WPS_ICONS = {
  brandW: () => makeSvg(15, "0 0 16 16", [
    svgNode("path", { d: "M1.8 3.2 5.1 12.8 8 6.4l2.9 6.4 3.3-9.6", stroke: "#f04828", "stroke-width": "2.1", "stroke-linecap": "round", "stroke-linejoin": "round" }),
  ]),
  docBadgeW: () => makeSvg(16, "0 0 16 16", [
    svgNode("rect", { x: "1", y: "1", width: "14", height: "14", rx: "3.2", fill: "#2b6cf6" }),
    svgNode("path", { d: "M3.8 4.6 5.7 11.4 8 6.5l2.3 4.9 1.9-6.8", stroke: "#ffffff", "stroke-width": "1.55", "stroke-linecap": "round", "stroke-linejoin": "round" }),
  ]),
  aiMark: () => makeSvg(14, "0 0 16 16", [
    svgNode("path", { d: "M8 2.2 2.6 13.8h2.7L8 7.6l2.7 6.2h2.7L8 2.2Z", fill: "#2b6cf6" }),
    svgNode("path", { d: "M5.4 10.6h5.2l1 2.2H4.4l1-2.2Z", fill: "#e84c64" }),
  ]),
  vipHex: () => makeSvg(16, "0 0 16 16", [
    svgNode("path", { d: "M8 1.3 14 4.7v6.6L8 14.7 2 11.3V4.7L8 1.3Z", fill: "#232323" }),
    svgNode("path", { d: "M5 6.3 10.2 4.5M4.8 9.2 11 7M6 11.5l5-1.8", stroke: "#f0a83c", "stroke-width": "1.35", "stroke-linecap": "round" }),
  ]),
  multiWin: () => strokeIcon(["M2.5 4.5h7.5v8.5H2.5z", "M6 4.5V2.8h7.5v8.5H10"], 15, 1.25),
  cube: () => strokeIcon(["M8 1.8 13.5 5v6L8 14.2 2.5 11V5L8 1.8Z", "M2.5 5 8 8.2 13.5 5", "M8 8.2v6"], 15, 1.25),
  menuLines: () => strokeIcon(["M2.5 4h11", "M2.5 8h11", "M2.5 12h11"], 14, 1.35),
  save: () => strokeIcon(["M3 2.5h8l2.5 2.5v8.5H3V2.5Z", "M5.2 2.5v3.8h5V2.5", "M5 13.5V9.2h6v4.3"], 15, 1.25),
  pdfLoop: () => strokeIcon(["M5 12.5V3.5h4.2a2.4 2.4 0 0 1 0 4.8H5", "M3.2 10.8a2 2 0 1 0 3.6 1.2"], 15, 1.25),
  print: () => strokeIcon(["M4.5 5V2.5h7V5", "M2.5 5h11v5.5h-2.5V8.5h-6v2H2.5V5Z", "M5 8.5h6v5H5v-5Z"], 15, 1.25),
  preview: () => strokeIcon(["M3.5 2.5h7l2.5 2.5v8.5h-9.5V2.5Z", "M9.5 9.5a2 2 0 1 0-2.8-2.8 2 2 0 0 0 2.8 2.8Z", "m11 11 1.6 1.6"], 15, 1.25),
  undo: () => strokeIcon(["M6 4.5 3 7.5l3 3", "M3.2 7.5h6.3a3.5 3.5 0 0 1 0 7H8"], 15, 1.25),
  redo: () => strokeIcon(["m10 4.5 3 3-3 3", "M12.8 7.5H6.5a3.5 3.5 0 0 0 0 7H8"], 15, 1.25),
  chevDown: (sz = 10) => strokeIcon(["m3.5 6 4.5 4.5L12.5 6"], sz, 1.5),
  search: (sz = 13) => strokeIcon(["M10.8 10.8 13.8 13.8", "M7 11.8A4.8 4.8 0 1 0 7 2.2a4.8 4.8 0 0 0 0 9.6Z"], sz, 1.35),
  cloudUp: () => makeSvg(15, "0 0 16 16", [
    svgNode("path", { d: "M4.5 12.2H3.8a2.6 2.6 0 0 1-.4-5.2A3.8 3.8 0 0 1 10.8 6a2.5 2.5 0 0 1 .8 4.9h-1", stroke: "#666666", "stroke-width": "1.25", "stroke-linecap": "round" }),
    svgNode("path", { d: "M8 13V8.2m0 0L6.2 10M8 8.2 9.8 10", stroke: "#1f69e0", "stroke-width": "1.35", "stroke-linecap": "round", "stroke-linejoin": "round" }),
  ]),
  share: () => strokeIcon(["M9.5 3.5h3v3", "M12.3 3.7 7.2 8.8", "M12.5 8.8v3.7h-9v-9h3.7"], 13, 1.4),
  brush: () => makeSvg(21, "0 0 22 22", [
    svgNode("path", { d: "M5 10h12v3.5H5V10Z", stroke: "currentColor", "stroke-width": "1.3" }),
    svgNode("path", { d: "M9.3 10V5.2a1.7 1.7 0 0 1 3.4 0V10", fill: "#f3b562", stroke: "currentColor", "stroke-width": "1.2" }),
    svgNode("path", { d: "M5.5 13.5h11l-1 4.5h-9l-1-4.5Z", stroke: "currentColor", "stroke-width": "1.3", "stroke-linejoin": "round" }),
  ]),
  paste: () => makeSvg(21, "0 0 22 22", [
    svgNode("path", { d: "M7 4.5H5a1.5 1.5 0 0 0-1.5 1.5v11A1.5 1.5 0 0 0 5 18.5h6", stroke: "currentColor", "stroke-width": "1.3" }),
    svgNode("rect", { x: "6.8", y: "2.8", width: "5.4", height: "2.8", rx: "1", stroke: "currentColor", "stroke-width": "1.2", fill: "#fff" }),
    svgNode("rect", { x: "10.5", y: "9", width: "7.5", height: "9.5", rx: "1.2", fill: "#69a1ff", stroke: "#2b6cf6", "stroke-width": "1.2" }),
  ]),
  cut: () => strokeIcon(["M5 12.5a1.8 1.8 0 1 0 0-3.6 1.8 1.8 0 0 0 0 3.6Z", "M11 12.5a1.8 1.8 0 1 0 0-3.6 1.8 1.8 0 0 0 0 3.6Z", "M6.3 9.3 12 3", "M9.7 9.3 4 3"], 13, 1.2),
  copy: () => strokeIcon(["M5.5 5.5h7v8h-7z", "M3.5 10.5v-8h7"], 13, 1.2),
  eraser: () => strokeIcon(["M9.5 3.2 13.8 7.5 7.5 13.8H3.8L2.2 12.2 9.5 3.2Z", "M6.5 6.2l4.3 4.3", "M7.5 13.8h6.3"], 14, 1.25),
  outlineA: () => strokeIcon(["M8 3 4.2 13h2l.8-2.2h2l.8 2.2h2L8 3Z", "M6.8 9h2.4"], 14, 1.1),
  highlight: () => makeSvg(15, "0 0 16 16", [
    svgNode("path", { d: "M9.6 2.5 12.8 5.7 7.2 11.3H4v-3.2l5.6-5.6Z", stroke: "currentColor", "stroke-width": "1.2", "stroke-linejoin": "round" }),
    svgNode("rect", { x: "2.2", y: "13", width: "11.6", height: "2.2", rx: ".8", fill: "#cfcfcf" }),
  ]),
  fontColor: () => makeSvg(15, "0 0 16 16", [
    svgNode("path", { d: "M8 2.3 4.3 11h1.5l.8-2h2.8l.8 2h1.5L8 2.3Zm-.9 5.6L8 5.2l.9 2.7H7.1Z", fill: "currentColor" }),
    svgNode("rect", { x: "2", y: "12.6", width: "12", height: "2.5", rx: ".8", fill: "#0a2cff" }),
  ]),
  boxedA: () => makeSvg(15, "0 0 16 16", [
    svgNode("rect", { x: "2.2", y: "2.2", width: "11.6", height: "11.6", rx: "1.2", stroke: "currentColor", "stroke-width": "1.15" }),
    svgNode("path", { d: "M8 4.4 5.2 11.6h1.3l.6-1.6h1.8l.6 1.6h1.3L8 4.4Z", fill: "currentColor" }),
  ]),
  ul: () => strokeIcon(["M6 4.2h7.5", "M6 8h7.5", "M6 11.8h7.5", "M3 4.2h.2", "M3 8h.2", "M3 11.8h.2"], 14, 1.4),
  ol: () => strokeIcon(["M6.5 4.2h7", "M6.5 8h7", "M6.5 11.8h7", "M2.8 3.5v2.2", "M2.4 9.5h1.6l-1.6 2.2h1.6"], 14, 1.25),
  outdent: () => strokeIcon(["M7.5 4h6", "M7.5 8h6", "M3 12h10.5", "M5.2 5.5 2.7 8l2.5 2.5"], 14, 1.25),
  indent: () => strokeIcon(["M7.5 4h6", "M7.5 8h6", "M3 12h10.5", "m2.7 5.5 2.5 2.5-2.5 2.5"], 14, 1.25),
  wrap: () => strokeIcon(["M3 5h9a2 2 0 0 1 0 4H5", "m6.8 7.2-2 1.8 2 1.8", "M3 12.5h5"], 14, 1.25),
  sort: () => strokeIcon(["M4.5 3v10", "m2.5 10.8 2 2.2 2-2.2", "M8.5 4.5h5", "M8.5 8h4", "M8.5 11.5h2.8"], 14, 1.25),
  pilcrow: () => strokeIcon(["M2.5 4.5v7", "M13.5 4.5v7", "M6 8h.2", "M10 8h.2"], 14, 1.35),
  alLeft: () => strokeIcon(["M2.5 3.8h11", "M2.5 6.6h7.5", "M2.5 9.4h11", "M2.5 12.2h7.5"], 14, 1.25),
  alCenter: () => strokeIcon(["M2.5 3.8h11", "M4.5 6.6h7", "M2.5 9.4h11", "M4.5 12.2h7"], 14, 1.25),
  alRight: () => strokeIcon(["M2.5 3.8h11", "M6 6.6h7.5", "M2.5 9.4h11", "M6 12.2h7.5"], 14, 1.25),
  alJustify: () => strokeIcon(["M2.5 3.8h11", "M2.5 6.6h11", "M2.5 9.4h11", "M2.5 12.2h11"], 14, 1.25),
  alDist: () => strokeIcon(["M2.2 3.5v9", "M13.8 3.5v9", "M4.5 6.2h7", "M4.5 9.8h7"], 14, 1.2),
  lineH: () => makeSvg(14, "0 0 16 16", [
    svgNode("path", { d: "M4 3v10M2.5 4.6 4 3l1.5 1.6M2.5 11.4 4 13l1.5-1.6", stroke: "#2b6cf6", "stroke-width": "1.2", "stroke-linecap": "round", "stroke-linejoin": "round" }),
    svgNode("path", { d: "M8 4.5h5.5M8 8h5.5M8 11.5h5.5", stroke: "currentColor", "stroke-width": "1.25", "stroke-linecap": "round" }),
  ]),
  bucket: () => makeSvg(14, "0 0 16 16", [
    svgNode("path", { d: "M6.5 3.2 11.2 8 7.2 12 2.5 7.2 6.5 3.2Z", stroke: "currentColor", "stroke-width": "1.2" }),
    svgNode("rect", { x: "2", y: "13.2", width: "12", height: "1.8", rx: ".7", fill: "#d88a8a" }),
  ]),
  borders: () => strokeIcon(["M2.5 2.5h11v11h-11z", "M8 2.5v11", "M2.5 8h11"], 14, 1.15),
  styleSet: () => makeSvg(21, "0 0 22 22", [
    svgNode("path", { d: "M9.5 4.2 5 16h2l1.1-3h4.2l1.1 3h2L10.9 4.2H9.5Zm-1 7.3 1.7-4.7 1.7 4.7H8.5Z", fill: "currentColor" }),
    svgNode("path", { d: "M13.5 13.5 17.8 9.2l1.5 1.5-4.3 4.3-2.1.6.6-2.1Z", fill: "#f08a38", stroke: "currentColor", "stroke-width": "1" }),
  ]),
  findBig: () => strokeIcon(["M10 10a4.8 4.8 0 1 0-6.8-6.8A4.8 4.8 0 0 0 10 10Z", "m10.2 10.2 3.8 3.8"], 20, 1.3),
  cursor: () => strokeIcon(["M4 2.5 12 8.2l-3.4.8 1.8 4-1.7.8-1.8-4L4 12.2V2.5Z"], 13, 1.2),
  translate: () => strokeIcon(["M2.2 2.8h6.5v6.5H2.2z", "M7.5 6.8h6.3v6.4H7.5z", "M4.2 7.6 5.5 4.2 6.8 7.6"], 13, 1.15),
  aiDoc: () => strokeIcon(["M4.5 2.5h7l2.5 2.5v9.5h-9.5V2.5Z", "M7 7.5h4", "M7 10.2h3", "M12.2 11.5v2.4m-1.2-1.2h2.4"], 20, 1.25),
  typoDoc: () => strokeIcon(["M3.5 4.5h9", "M3.5 8h9", "M3.5 11.5h9", "M6.5 4.5 5 8h3L6.5 4.5Z"], 20, 1.25),
  arrange: () => strokeIcon(["M3.5 3.5h6v6h-6z", "M7.5 7.5h6v6h-6z"], 20, 1.25),
  greenDot: () => makeSvg(12, "0 0 12 12", [
    svgNode("circle", { cx: "6", cy: "6", r: "5", fill: "#43b234" }),
    svgNode("circle", { cx: "6", cy: "6", r: "1.7", fill: "#ffffff" }),
  ]),
  eye: () => strokeIcon(["M1.8 8s2.4-4 6.2-4 6.2 4 6.2 4-2.4 4-6.2 4-6.2-4-6.2-4Z", "M8 9.7a1.7 1.7 0 1 0 0-3.4 1.7 1.7 0 0 0 0 3.4Z"], 14, 1.2),
  stPage: () => strokeIcon(["M3.5 2.2h9v11.6h-9z", "M5.8 5.2h4.4", "M5.8 8h4.4", "M5.8 10.8h2.8"], 13, 1.2),
  stOutline: () => strokeIcon(["M2.8 2.5h10.4v11H2.8z", "M5.2 5.5h5.5", "M5.2 8h5.5", "M5.2 10.5h3.5"], 13, 1.2),
  stGlobe: () => strokeIcon(["M8 13.8A5.8 5.8 0 1 0 8 2.2a5.8 5.8 0 0 0 0 11.6Z", "M2.4 8h11.2", "M8 2.3c1.8 1.7 1.8 9.7 0 11.4", "M8 2.3c-1.8 1.7-1.8 9.7 0 11.4"], 13, 1.15),
  stPen: () => strokeIcon(["m10.5 2.8 2.7 2.7L6.5 12.2H3.8V9.5l6.7-6.7Z", "M2.8 13.8h10.4"], 13, 1.2),
  fitBox: () => strokeIcon(["M2.5 5.2V2.5h2.7M10.8 2.5h2.7v2.7M13.5 10.8v2.7h-2.7M5.2 13.5H2.5v-2.7", "M5.5 5.5h5v5h-5z"], 13, 1.2),
  expand: () => strokeIcon(["M6 2.5H2.5V6M10 2.5h3.5V6M13.5 10v3.5H10M2.5 10v3.5H6"], 13, 1.25),
};

const VSC_ICONS = {
  arrowL: () => strokeIcon(["M12.8 8H3.2", "M7 4.2 3.2 8 7 11.8"], 14, 1.25),
  arrowR: () => strokeIcon(["M3.2 8h9.6", "M9 4.2 12.8 8 9 11.8"], 14, 1.25),
  copilotChat: () => strokeIcon(["M2.5 3.5h9v6.5H6l-3.5 2.5V3.5Z", "M13 2.5v2.4M11.8 3.7h2.4"], 13, 1.2),
  hexHalf: () => makeSvg(14, "0 0 16 16", [
    svgNode("path", { d: "M8 1.8 13.4 4.9v6.2L8 14.2 2.6 11.1V4.9L8 1.8Z", stroke: "currentColor", "stroke-width": "1.2" }),
    svgNode("path", { d: "M8 1.8v12.4L2.6 11.1V4.9L8 1.8Z", fill: "currentColor", opacity: ".55" }),
  ]),
  layLeft: () => strokeIcon(["M2.2 2.8h11.6v10.4H2.2z", "M6.2 2.8v10.4"], 14, 1.2),
  layGrid: () => strokeIcon(["M2.4 2.6h4.6v4.6H2.4z", "M9 2.6h4.6v4.6H9z", "M2.4 9h4.6v4.4H2.4z", "M9 9h4.6v4.4H9z"], 14, 1.2),
  layPanel: () => strokeIcon(["M2.2 2.8h11.6v10.4H2.2z", "M2.2 9.6h11.6"], 14, 1.2),
  layRight: () => strokeIcon(["M2.2 2.8h11.6v10.4H2.2z", "M9.8 2.8v10.4"], 14, 1.2),
  actFiles: () => strokeIcon(["M6 2h6l3 3v8.5a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V3a1 1 0 0 1 1-1Z", "M11.5 2v3.5H15", "M3.2 5v9.5a1.3 1.3 0 0 0 1.3 1.3H12"], 22, 1.25, "0 0 18 18"),
  actSearch: () => strokeIcon(["M11.8 11.8 15.8 15.8", "M7.6 13.2A5.6 5.6 0 1 0 7.6 2a5.6 5.6 0 0 0 0 11.2Z"], 22, 1.3, "0 0 18 18"),
  actGit: () => strokeIcon(["M6 4.8a1.8 1.8 0 1 0 0-3.6 1.8 1.8 0 0 0 0 3.6Z", "M6 16.8a1.8 1.8 0 1 0 0-3.6 1.8 1.8 0 0 0 0 3.6Z", "M12.6 8.6a1.8 1.8 0 1 0 0-3.6 1.8 1.8 0 0 0 0 3.6Z", "M6 4.8v8.4", "M12.6 8.6c0 2.6-2 3.2-6.6 3.6"], 22, 1.3, "0 0 18 18"),
  actDebug: () => strokeIcon(["M6.5 3.2 15 8l-5.2 3", "M5.8 10.2a2.4 2.4 0 1 0 0 4.8 2.4 2.4 0 0 0 0-4.8Z", "M3.5 10.5 2.3 9.5M8.1 10.5l1.2-1M3.2 12.6H2M9.6 12.6h-1.2M3.6 14.7l-1.2 1M8 14.7l1.2 1"], 22, 1.25, "0 0 18 18"),
  actExt: () => strokeIcon(["M2.5 5.5h5v5h-5z", "M2.5 10.5h5v5h-5z", "M7.5 10.5h5v5h-5z", "M11.6 2.2 15.6 6.2 12.1 9.7 8.1 5.7 11.6 2.2Z"], 22, 1.25, "0 0 18 18"),
  actUser: () => strokeIcon(["M9 16.2A7.2 7.2 0 1 0 9 1.8a7.2 7.2 0 0 0 0 14.4Z", "M9 9.2a2.3 2.3 0 1 0 0-4.6 2.3 2.3 0 0 0 0 4.6Z", "M4.6 14.3c.9-2 2.4-3 4.4-3s3.5 1 4.4 3"], 22, 1.25, "0 0 18 18"),
  actGear: () => strokeIcon([
    "M9 11.3a2.3 2.3 0 1 0 0-4.6 2.3 2.3 0 0 0 0 4.6Z",
    "M7.8 2.2h2.4l.4 1.7 1.4.6 1.5-.9 1.7 1.7-.9 1.5.6 1.4 1.7.4v2.4l-1.7.4-.6 1.4.9 1.5-1.7 1.7-1.5-.9-1.4.6-.4 1.7H7.8l-.4-1.7-1.4-.6-1.5.9-1.7-1.7.9-1.5-.6-1.4-1.7-.4V8.6l1.7-.4.6-1.4-.9-1.5 1.7-1.7 1.5.9 1.4-.6.4-1.7Z",
  ], 22, 1.15, "0 0 18 18"),
  play: () => strokeIcon(["M4.5 2.8 13 8l-8.5 5.2V2.8Z"], 14, 1.2),
  splitH: () => strokeIcon(["M2.5 2.8h11v10.4h-11z", "M2.5 8h11"], 14, 1.2),
  dots: () => strokeIcon(["M3.5 8h.4", "M8 8h.4", "M12.5 8h.4"], 14, 1.8),
  remote: () => strokeIcon(["m3.5 5.2 3.2 3.2-3.2 3.2", "m12.5 4.2-3.2 3.2 3.2 3.2"], 13, 1.2),
  errCircle: () => strokeIcon(["M8 13.8A5.8 5.8 0 1 0 8 2.2a5.8 5.8 0 0 0 0 11.6Z", "m6 6 4 4m0-4-4 4"], 13, 1.15),
  warnTri: () => strokeIcon(["M8 2.5 14 13.2H2L8 2.5Z", "M8 6.5v3.2", "M8 11.5h.1"], 13, 1.15),
  zoomPlus: () => strokeIcon(["M10.8 10.8 13.8 13.8", "M7 11.6A4.6 4.6 0 1 0 7 2.4a4.6 4.6 0 0 0 0 9.2Z", "M7 5v4M5 7h4"], 13, 1.3),
  bell: () => strokeIcon(["M8 2.5a3.8 3.8 0 0 1 3.8 3.8v3l1.3 1.7H2.9l1.3-1.7v-3A3.8 3.8 0 0 1 8 2.5Z", "M6.6 12.8a1.5 1.5 0 0 0 2.8 0"], 13, 1.2),
};

function buildWpsRibbonPanes(wpsDom) {
  const caret = () => winEl("span", { class: "wps-caret", text: "▾" });
  const setWin = (patch) => () => { Object.assign(winPrefs, patch); saveWinPrefs(); syncDocumentTheme(); };
  const setPref = (patch, rerender) => () => { Object.assign(prefs, patch); savePrefs(); applyPrefs(); if (rerender) renderCurrentChapter(); };

  const tall = (iconFn, label, hasCaret, onClick, isActive) => {
    const b = winEl("button", { type: "button", class: "wps-tall-btn", onclick: onClick }, [
      iconFn(), winEl("span", {}, hasCaret ? [label + " ", caret()] : [label]),
    ]);
    if (isActive) wpsDom.syncers.push(() => b.classList.toggle("is-active", Boolean(isActive())));
    return b;
  };
  const sm = (children, onClick, isActive, title, extraCls = "") => {
    const b = winEl("button", { type: "button", class: ("wps-sm-btn " + extraCls).trim(), title, onclick: onClick }, children);
    if (isActive) wpsDom.syncers.push(() => b.classList.toggle("is-active", Boolean(isActive())));
    return b;
  };

  wpsDom.fontSel = winEl("select", {
    class: "wps-select font-w", "aria-label": "字体",
    onchange: (e) => { prefs.font = e.target.value; savePrefs(); applyPrefs(); },
  }, [["sans", "宋体 (正文)"], ["serif", "仿宋 (衬线)"], ["kai", "楷体"]].map(([v, t]) => winEl("option", { value: v, text: t })));

  wpsDom.sizeSel = winEl("select", {
    class: "wps-select size-w", "aria-label": "字号",
    onchange: (e) => { prefs.fs = Number(e.target.value); savePrefs(); applyPrefs(); },
  }, [[18, "五号"], [16, "小五"], [20, "四号"], [22, "三号"], [26, "二号"], [14, "六号"]].map(([v, t]) => winEl("option", { value: v, text: t })));

  const applyPreset = (id, font, fs, lh, bold) => () => {
    winPrefs.wpsPreset = id; winPrefs.wpsBold = bold; prefs.font = font; prefs.fs = fs; prefs.lh = lh;
    savePrefs(); saveWinPrefs(); applyPrefs();
  };
  const styleBtn = (id, text, style, fn) => {
    const b = winEl("button", { type: "button", class: "wps-style-item", style, text, onclick: fn });
    wpsDom.syncers.push(() => b.classList.toggle("is-active", winPrefs.wpsPreset === id));
    return b;
  };

  const homePane = winEl("div", { class: "wps-r-tabpane", "data-pane": "home" }, [
    winEl("div", { class: "wps-r-sec has-launcher" }, [
      tall(WPS_ICONS.brush, "格式刷", false, () => {
        Object.assign(winPrefs, { wpsBold: false, wpsItalic: false, wpsUnderline: false, wpsAlign: "justify", wpsPreset: "body" });
        saveWinPrefs(); syncDocumentTheme(); toast("已恢复默认段落格式");
      }),
      tall(WPS_ICONS.paste, "粘贴", true, () => {
        if (!winPrefs.wpsExtraTabs.includes("memo")) winPrefs.wpsExtraTabs.push("memo");
        winPrefs.wpsDocTab = winPrefs.wpsDocTab === "reader" ? "memo" : "reader";
        saveWinPrefs(); syncDocumentTheme();
      }),
      winEl("div", { class: "wps-2rows" }, [
        sm([WPS_ICONS.cut()], () => toast("阅读保护视图下不支持剪切"), null, "剪切", "is-dim"),
        sm([WPS_ICONS.copy()], async () => {
          const s = window.getSelection()?.toString();
          if (s) { try { await navigator.clipboard.writeText(s); toast("已复制选中文本"); return; } catch {} }
          toast("拖选正文文字后可复制");
        }, null, "复制", "is-dim"),
      ]),
    ]),
    winEl("div", { class: "wps-r-sec has-launcher" }, [
      winEl("div", { class: "wps-2rows" }, [
        winEl("div", { class: "wps-rline" }, [
          wpsDom.fontSel, wpsDom.sizeSel,
          sm([winEl("span", { style: "font-size:13px", text: "A" }), winEl("sup", { style: "font-size:9px", text: "+" })], () => $("#fs-plus").click(), null, "增大字号"),
          sm([winEl("span", { style: "font-size:13px", text: "A" }), winEl("sup", { style: "font-size:9px", text: "−" })], () => $("#fs-minus").click(), null, "减小字号"),
          sm([winEl("span", { class: "wps-wen-stack" }, [winEl("span", { text: "wen" }), winEl("span", { text: "文" })]), caret()], () => {
            const order = ["sans", "serif", "kai"];
            prefs.font = order[(order.indexOf(prefs.font) + 1) % order.length];
            savePrefs(); applyPrefs();
          }, null, "切换字体"),
          sm([WPS_ICONS.eraser()], () => { Object.assign(winPrefs, { wpsBold: false, wpsItalic: false, wpsUnderline: false }); saveWinPrefs(); syncDocumentTheme(); }, null, "清除格式"),
        ]),
        winEl("div", { class: "wps-rline" }, [
          sm([winEl("strong", { text: "B" })], () => setWin({ wpsBold: !winPrefs.wpsBold })(), () => winPrefs.wpsBold, "加粗"),
          sm([winEl("em", { style: "font-family:Georgia,serif", text: "I" })], () => setWin({ wpsItalic: !winPrefs.wpsItalic })(), () => winPrefs.wpsItalic, "倾斜"),
          sm([winEl("span", { style: "text-decoration:underline", text: "U" }), caret()], () => setWin({ wpsUnderline: !winPrefs.wpsUnderline })(), () => winPrefs.wpsUnderline, "下划线"),
          sm([winEl("span", { style: "text-decoration:line-through", text: "ab" }), caret()], null, null, "删除线"),
          sm(["X", winEl("sup", { style: "font-size:8px", text: "2" }), caret()], null, null, "上标"),
          sm([WPS_ICONS.outlineA(), caret()], null, null, "文字效果"),
          sm([WPS_ICONS.highlight(), caret()], highlightReaderSelection, null, "突出显示"),
          sm([WPS_ICONS.fontColor(), caret()], () => { prefs.darkMode = !prefs.darkMode; savePrefs(); applyPrefs(); }, null, "深浅对比"),
          sm([WPS_ICONS.boxedA()], () => setWin({ wpsRuler: !winPrefs.wpsRuler })(), () => winPrefs.wpsRuler, "标尺"),
        ]),
      ]),
    ]),
    winEl("div", { class: "wps-r-sec has-launcher" }, [
      winEl("div", { class: "wps-2rows" }, [
        winEl("div", { class: "wps-rline" }, [
          sm([WPS_ICONS.ul(), caret()], () => openDrawer(true), null, "章节列表"),
          sm([WPS_ICONS.ol(), caret()], () => setWin({ wpsNavOpen: !winPrefs.wpsNavOpen })(), () => winPrefs.wpsNavOpen, "导航窗格"),
          sm([WPS_ICONS.outdent()], () => setWin({ wpsMargin: "narrow" })(), () => winPrefs.wpsMargin === "narrow", "窄页边距"),
          sm([WPS_ICONS.indent()], () => setWin({ wpsMargin: "wide" })(), () => winPrefs.wpsMargin === "wide", "宽页边距"),
          sm([winEl("span", { style: "font-size:10px;color:#1f69e0", text: "↔" }), "A", caret()], () => setWin({ wpsMargin: "normal" })(), null, "标准页边距"),
          sm([WPS_ICONS.wrap(), caret()], () => { prefs.mode = prefs.mode === "scroll" ? "chapter" : "scroll"; savePrefs(); applyPrefs(); renderCurrentChapter(); }, null, "滚动/分页"),
          sm([WPS_ICONS.sort()], () => $("#btn-reverse")?.click(), null, "正倒序"),
          sm([WPS_ICONS.pilcrow()], () => setWin({ wpsRuler: !winPrefs.wpsRuler })(), () => winPrefs.wpsRuler, "标尺"),
        ]),
        winEl("div", { class: "wps-rline" }, [
          sm([WPS_ICONS.alLeft()], setWin({ wpsAlign: "left" }), () => winPrefs.wpsAlign === "left", "左对齐"),
          sm([WPS_ICONS.alCenter()], setWin({ wpsAlign: "center" }), () => winPrefs.wpsAlign === "center", "居中"),
          sm([WPS_ICONS.alRight()], setWin({ wpsAlign: "right" }), () => winPrefs.wpsAlign === "right", "右对齐"),
          sm([WPS_ICONS.alJustify()], setWin({ wpsAlign: "justify" }), () => winPrefs.wpsAlign === "justify", "两端对齐"),
          sm([WPS_ICONS.alDist()], setWin({ wpsAlign: "justify" }), null, "分散对齐"),
          sm([WPS_ICONS.lineH(), caret()], () => {
            const lhs = ["1.7", "1.85", "2.05"];
            prefs.lh = lhs[(lhs.indexOf(String(prefs.lh)) + 1) % lhs.length];
            savePrefs(); applyPrefs(); toast(`行距：${prefs.lh} 倍`);
          }, null, "行距"),
          winEl("span", { class: "wps-vdiv" }),
          sm([WPS_ICONS.bucket(), caret()], () => {
            const papers = ["white", "warm", "blue"];
            prefs.darkMode = false; winPrefs.wpsPaper = papers[(papers.indexOf(winPrefs.wpsPaper) + 1) % papers.length];
            savePrefs(); saveWinPrefs(); applyPrefs();
          }, null, "纸张底色"),
          sm([WPS_ICONS.borders(), caret()], toggleReaderSettings, null, "阅读设置"),
        ]),
      ]),
    ]),
    winEl("div", { class: "wps-r-sec has-launcher" }, [
      winEl("div", { class: "wps-gallery" }, [
        styleBtn("body", "正文", "font-size:12.5px", applyPreset("body", "sans", 18, "1.85", false)),
        styleBtn("h1", "标题 1", "font-size:16.5px;font-weight:700", applyPreset("h1", "sans", 22, "2.05", true)),
        styleBtn("h2", "标题 2", "font-size:14px;font-weight:700", applyPreset("h2", "sans", 20, "1.85", true)),
        styleBtn("h3", "标题 3", "font-size:13px;font-weight:700", applyPreset("h3", "serif", 18, "1.85", true)),
        styleBtn("h4", "标题 4", "font-size:12.5px;font-weight:700", applyPreset("h4", "kai", 18, "1.85", false)),
        styleBtn("def", "默认段落字体", "font-size:11.5px", applyPreset("def", "sans", 16, "1.7", false)),
        winEl("div", { class: "wps-gal-spin" }, [winEl("span", { text: "▴" }), winEl("span", { text: "▾" })]),
      ]),
      tall(WPS_ICONS.styleSet, "样式集", true, toggleReaderSettings),
    ]),
    winEl("div", { class: "wps-r-sec" }, [
      tall(WPS_ICONS.findBig, "查找替换", true, () => wpsDom.findInput?.focus()),
      winEl("div", { class: "wps-2rows" }, [
        sm([WPS_ICONS.cursor(), "选择", caret()], highlightReaderSelection, null, "选择高亮"),
        sm([WPS_ICONS.translate(), "翻译", caret()], () => { const s = collectReaderStats(); toast(`本章共 ${s.chars.toLocaleString()} 字 · ${s.paras} 段`); }, null, "字数统计"),
      ]),
    ]),
    winEl("div", { class: "wps-r-sec" }, [
      tall(WPS_ICONS.aiDoc, "AI 排版", true, () => {
        const ws = ["auto", "800", "1000", "1280"];
        prefs.width = ws[(ws.indexOf(String(prefs.width)) + 1) % ws.length];
        savePrefs(); applyPrefs(); toast(`页宽：${prefs.width === "auto" ? "自适应" : prefs.width + "px"}`);
      }),
      tall(WPS_ICONS.typoDoc, "文字排版", true, () => { prefs.mode = prefs.mode === "scroll" ? "chapter" : "scroll"; savePrefs(); applyPrefs(); renderCurrentChapter(); }),
      tall(WPS_ICONS.arrange, "排列", true, () => openDrawer(true)),
    ]),
  ]);

  const pagePane = winEl("div", { class: "wps-r-tabpane", "data-pane": "page", hidden: true }, [
    winEl("div", { class: "wps-r-sec" }, [["narrow", "窄边距"], ["normal", "标准边距"], ["wide", "宽边距"]].map(([m, t]) => sm([t], setWin({ wpsMargin: m }), () => winPrefs.wpsMargin === m))),
    winEl("div", { class: "wps-r-sec" }, [
      ...[["white", "纯白纸张"], ["warm", "护眼暖米"], ["blue", "清爽冷蓝"]].map(([p, t]) => sm([t], () => { prefs.darkMode = false; setWin({ wpsPaper: p })(); savePrefs(); applyPrefs(); }, () => !prefs.darkMode && winPrefs.wpsPaper === p)),
      sm(["夜间深色"], () => { prefs.darkMode = !prefs.darkMode; savePrefs(); applyPrefs(); }, () => prefs.darkMode),
    ]),
    winEl("div", { class: "wps-r-sec" }, [["auto", "默认页宽"], ["800", "800px"], ["1000", "1000px"], ["1280", "1280px"]].map(([w, t]) => sm([t], setPref({ width: w }), () => String(prefs.width) === w))),
  ]);

  const viewPane = winEl("div", { class: "wps-r-tabpane", "data-pane": "view", hidden: true }, [
    winEl("div", { class: "wps-r-sec" }, [
      sm(["导航窗格"], () => setWin({ wpsNavOpen: !winPrefs.wpsNavOpen })(), () => winPrefs.wpsNavOpen),
      sm(["顶部标尺"], () => setWin({ wpsRuler: !winPrefs.wpsRuler })(), () => winPrefs.wpsRuler),
      sm(["连续滚动"], setPref({ mode: "scroll" }, true), () => prefs.mode === "scroll"),
      sm(["单章翻页"], setPref({ mode: "chapter" }, true), () => prefs.mode === "chapter"),
    ]),
    winEl("div", { class: "wps-r-sec" }, [
      ...[80, 100, 125, 150, 175].map(z => sm([`${z}%`], () => stepWindowZoom(0, z), () => winPrefs.zoom === z)),
      sm(["全屏阅读"], () => fullscreenButton.click()),
      sm(["退出文档主题"], exitWindowTheme),
    ]),
  ]);

  return [homePane, pagePane, viewPane];
}
