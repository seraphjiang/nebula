// tests/views/migrate.spec.tsx
import { test } from "node:test";
import assert from "node:assert/strict";

// ../../../node_modules/preact/dist/preact.mjs
var n;
var l;
var u;
var t;
var i;
var o;
var r;
var f;
var e;
var c;
var s;
var a;
var h = {};
var v = [];
var p = /acit|ex(?:s|g|n|p|$)|rph|grid|ows|mnc|ntw|ine[ch]|zoo|^ord|itera/i;
var y = Array.isArray;
function d(n3, l3) {
  for (var u5 in l3) n3[u5] = l3[u5];
  return n3;
}
function w(n3) {
  n3 && n3.parentNode && n3.parentNode.removeChild(n3);
}
function _(l3, u5, t3) {
  var i4, o4, r4, f4 = {};
  for (r4 in u5) "key" == r4 ? i4 = u5[r4] : "ref" == r4 ? o4 = u5[r4] : f4[r4] = u5[r4];
  if (arguments.length > 2 && (f4.children = arguments.length > 3 ? n.call(arguments, 2) : t3), "function" == typeof l3 && null != l3.defaultProps) for (r4 in l3.defaultProps) void 0 === f4[r4] && (f4[r4] = l3.defaultProps[r4]);
  return g(l3, f4, i4, o4, null);
}
function g(n3, t3, i4, o4, r4) {
  var f4 = { type: n3, props: t3, key: i4, ref: o4, __k: null, __: null, __b: 0, __e: null, __d: void 0, __c: null, constructor: void 0, __v: null == r4 ? ++u : r4, __i: -1, __u: 0 };
  return null == r4 && null != l.vnode && l.vnode(f4), f4;
}
function b(n3) {
  return n3.children;
}
function k(n3, l3) {
  this.props = n3, this.context = l3;
}
function x(n3, l3) {
  if (null == l3) return n3.__ ? x(n3.__, n3.__i + 1) : null;
  for (var u5; l3 < n3.__k.length; l3++) if (null != (u5 = n3.__k[l3]) && null != u5.__e) return u5.__e;
  return "function" == typeof n3.type ? x(n3) : null;
}
function C(n3) {
  var l3, u5;
  if (null != (n3 = n3.__) && null != n3.__c) {
    for (n3.__e = n3.__c.base = null, l3 = 0; l3 < n3.__k.length; l3++) if (null != (u5 = n3.__k[l3]) && null != u5.__e) {
      n3.__e = n3.__c.base = u5.__e;
      break;
    }
    return C(n3);
  }
}
function S(n3) {
  (!n3.__d && (n3.__d = true) && i.push(n3) && !M.__r++ || o !== l.debounceRendering) && ((o = l.debounceRendering) || r)(M);
}
function M() {
  var n3, u5, t3, o4, r4, e3, c3, s3;
  for (i.sort(f); n3 = i.shift(); ) n3.__d && (u5 = i.length, o4 = void 0, e3 = (r4 = (t3 = n3).__v).__e, c3 = [], s3 = [], t3.__P && ((o4 = d({}, r4)).__v = r4.__v + 1, l.vnode && l.vnode(o4), O(t3.__P, o4, r4, t3.__n, t3.__P.namespaceURI, 32 & r4.__u ? [e3] : null, c3, null == e3 ? x(r4) : e3, !!(32 & r4.__u), s3), o4.__v = r4.__v, o4.__.__k[o4.__i] = o4, j(c3, o4, s3), o4.__e != e3 && C(o4)), i.length > u5 && i.sort(f));
  M.__r = 0;
}
function P(n3, l3, u5, t3, i4, o4, r4, f4, e3, c3, s3) {
  var a3, p3, y3, d3, w3, _3 = t3 && t3.__k || v, g4 = l3.length;
  for (u5.__d = e3, $(u5, l3, _3), e3 = u5.__d, a3 = 0; a3 < g4; a3++) null != (y3 = u5.__k[a3]) && (p3 = -1 === y3.__i ? h : _3[y3.__i] || h, y3.__i = a3, O(n3, y3, p3, i4, o4, r4, f4, e3, c3, s3), d3 = y3.__e, y3.ref && p3.ref != y3.ref && (p3.ref && N(p3.ref, null, y3), s3.push(y3.ref, y3.__c || d3, y3)), null == w3 && null != d3 && (w3 = d3), 65536 & y3.__u || p3.__k === y3.__k ? e3 = I(y3, e3, n3) : "function" == typeof y3.type && void 0 !== y3.__d ? e3 = y3.__d : d3 && (e3 = d3.nextSibling), y3.__d = void 0, y3.__u &= -196609);
  u5.__d = e3, u5.__e = w3;
}
function $(n3, l3, u5) {
  var t3, i4, o4, r4, f4, e3 = l3.length, c3 = u5.length, s3 = c3, a3 = 0;
  for (n3.__k = [], t3 = 0; t3 < e3; t3++) null != (i4 = l3[t3]) && "boolean" != typeof i4 && "function" != typeof i4 ? (r4 = t3 + a3, (i4 = n3.__k[t3] = "string" == typeof i4 || "number" == typeof i4 || "bigint" == typeof i4 || i4.constructor == String ? g(null, i4, null, null, null) : y(i4) ? g(b, { children: i4 }, null, null, null) : void 0 === i4.constructor && i4.__b > 0 ? g(i4.type, i4.props, i4.key, i4.ref ? i4.ref : null, i4.__v) : i4).__ = n3, i4.__b = n3.__b + 1, o4 = null, -1 !== (f4 = i4.__i = L(i4, u5, r4, s3)) && (s3--, (o4 = u5[f4]) && (o4.__u |= 131072)), null == o4 || null === o4.__v ? (-1 == f4 && a3--, "function" != typeof i4.type && (i4.__u |= 65536)) : f4 !== r4 && (f4 == r4 - 1 ? a3-- : f4 == r4 + 1 ? a3++ : (f4 > r4 ? a3-- : a3++, i4.__u |= 65536))) : i4 = n3.__k[t3] = null;
  if (s3) for (t3 = 0; t3 < c3; t3++) null != (o4 = u5[t3]) && 0 == (131072 & o4.__u) && (o4.__e == n3.__d && (n3.__d = x(o4)), V(o4, o4));
}
function I(n3, l3, u5) {
  var t3, i4;
  if ("function" == typeof n3.type) {
    for (t3 = n3.__k, i4 = 0; t3 && i4 < t3.length; i4++) t3[i4] && (t3[i4].__ = n3, l3 = I(t3[i4], l3, u5));
    return l3;
  }
  n3.__e != l3 && (l3 && n3.type && !u5.contains(l3) && (l3 = x(n3)), u5.insertBefore(n3.__e, l3 || null), l3 = n3.__e);
  do {
    l3 = l3 && l3.nextSibling;
  } while (null != l3 && 8 === l3.nodeType);
  return l3;
}
function L(n3, l3, u5, t3) {
  var i4 = n3.key, o4 = n3.type, r4 = u5 - 1, f4 = u5 + 1, e3 = l3[u5];
  if (null === e3 || e3 && i4 == e3.key && o4 === e3.type && 0 == (131072 & e3.__u)) return u5;
  if (t3 > (null != e3 && 0 == (131072 & e3.__u) ? 1 : 0)) for (; r4 >= 0 || f4 < l3.length; ) {
    if (r4 >= 0) {
      if ((e3 = l3[r4]) && 0 == (131072 & e3.__u) && i4 == e3.key && o4 === e3.type) return r4;
      r4--;
    }
    if (f4 < l3.length) {
      if ((e3 = l3[f4]) && 0 == (131072 & e3.__u) && i4 == e3.key && o4 === e3.type) return f4;
      f4++;
    }
  }
  return -1;
}
function T(n3, l3, u5) {
  "-" === l3[0] ? n3.setProperty(l3, null == u5 ? "" : u5) : n3[l3] = null == u5 ? "" : "number" != typeof u5 || p.test(l3) ? u5 : u5 + "px";
}
function A(n3, l3, u5, t3, i4) {
  var o4;
  n: if ("style" === l3) if ("string" == typeof u5) n3.style.cssText = u5;
  else {
    if ("string" == typeof t3 && (n3.style.cssText = t3 = ""), t3) for (l3 in t3) u5 && l3 in u5 || T(n3.style, l3, "");
    if (u5) for (l3 in u5) t3 && u5[l3] === t3[l3] || T(n3.style, l3, u5[l3]);
  }
  else if ("o" === l3[0] && "n" === l3[1]) o4 = l3 !== (l3 = l3.replace(/(PointerCapture)$|Capture$/i, "$1")), l3 = l3.toLowerCase() in n3 || "onFocusOut" === l3 || "onFocusIn" === l3 ? l3.toLowerCase().slice(2) : l3.slice(2), n3.l || (n3.l = {}), n3.l[l3 + o4] = u5, u5 ? t3 ? u5.u = t3.u : (u5.u = e, n3.addEventListener(l3, o4 ? s : c, o4)) : n3.removeEventListener(l3, o4 ? s : c, o4);
  else {
    if ("http://www.w3.org/2000/svg" == i4) l3 = l3.replace(/xlink(H|:h)/, "h").replace(/sName$/, "s");
    else if ("width" != l3 && "height" != l3 && "href" != l3 && "list" != l3 && "form" != l3 && "tabIndex" != l3 && "download" != l3 && "rowSpan" != l3 && "colSpan" != l3 && "role" != l3 && "popover" != l3 && l3 in n3) try {
      n3[l3] = null == u5 ? "" : u5;
      break n;
    } catch (n4) {
    }
    "function" == typeof u5 || (null == u5 || false === u5 && "-" !== l3[4] ? n3.removeAttribute(l3) : n3.setAttribute(l3, "popover" == l3 && 1 == u5 ? "" : u5));
  }
}
function F(n3) {
  return function(u5) {
    if (this.l) {
      var t3 = this.l[u5.type + n3];
      if (null == u5.t) u5.t = e++;
      else if (u5.t < t3.u) return;
      return t3(l.event ? l.event(u5) : u5);
    }
  };
}
function O(n3, u5, t3, i4, o4, r4, f4, e3, c3, s3) {
  var a3, h3, v3, p3, w3, _3, g4, m2, x3, C3, S2, M2, $2, I2, H, L2, T3 = u5.type;
  if (void 0 !== u5.constructor) return null;
  128 & t3.__u && (c3 = !!(32 & t3.__u), r4 = [e3 = u5.__e = t3.__e]), (a3 = l.__b) && a3(u5);
  n: if ("function" == typeof T3) try {
    if (m2 = u5.props, x3 = "prototype" in T3 && T3.prototype.render, C3 = (a3 = T3.contextType) && i4[a3.__c], S2 = a3 ? C3 ? C3.props.value : a3.__ : i4, t3.__c ? g4 = (h3 = u5.__c = t3.__c).__ = h3.__E : (x3 ? u5.__c = h3 = new T3(m2, S2) : (u5.__c = h3 = new k(m2, S2), h3.constructor = T3, h3.render = q), C3 && C3.sub(h3), h3.props = m2, h3.state || (h3.state = {}), h3.context = S2, h3.__n = i4, v3 = h3.__d = true, h3.__h = [], h3._sb = []), x3 && null == h3.__s && (h3.__s = h3.state), x3 && null != T3.getDerivedStateFromProps && (h3.__s == h3.state && (h3.__s = d({}, h3.__s)), d(h3.__s, T3.getDerivedStateFromProps(m2, h3.__s))), p3 = h3.props, w3 = h3.state, h3.__v = u5, v3) x3 && null == T3.getDerivedStateFromProps && null != h3.componentWillMount && h3.componentWillMount(), x3 && null != h3.componentDidMount && h3.__h.push(h3.componentDidMount);
    else {
      if (x3 && null == T3.getDerivedStateFromProps && m2 !== p3 && null != h3.componentWillReceiveProps && h3.componentWillReceiveProps(m2, S2), !h3.__e && (null != h3.shouldComponentUpdate && false === h3.shouldComponentUpdate(m2, h3.__s, S2) || u5.__v === t3.__v)) {
        for (u5.__v !== t3.__v && (h3.props = m2, h3.state = h3.__s, h3.__d = false), u5.__e = t3.__e, u5.__k = t3.__k, u5.__k.some(function(n4) {
          n4 && (n4.__ = u5);
        }), M2 = 0; M2 < h3._sb.length; M2++) h3.__h.push(h3._sb[M2]);
        h3._sb = [], h3.__h.length && f4.push(h3);
        break n;
      }
      null != h3.componentWillUpdate && h3.componentWillUpdate(m2, h3.__s, S2), x3 && null != h3.componentDidUpdate && h3.__h.push(function() {
        h3.componentDidUpdate(p3, w3, _3);
      });
    }
    if (h3.context = S2, h3.props = m2, h3.__P = n3, h3.__e = false, $2 = l.__r, I2 = 0, x3) {
      for (h3.state = h3.__s, h3.__d = false, $2 && $2(u5), a3 = h3.render(h3.props, h3.state, h3.context), H = 0; H < h3._sb.length; H++) h3.__h.push(h3._sb[H]);
      h3._sb = [];
    } else do {
      h3.__d = false, $2 && $2(u5), a3 = h3.render(h3.props, h3.state, h3.context), h3.state = h3.__s;
    } while (h3.__d && ++I2 < 25);
    h3.state = h3.__s, null != h3.getChildContext && (i4 = d(d({}, i4), h3.getChildContext())), x3 && !v3 && null != h3.getSnapshotBeforeUpdate && (_3 = h3.getSnapshotBeforeUpdate(p3, w3)), P(n3, y(L2 = null != a3 && a3.type === b && null == a3.key ? a3.props.children : a3) ? L2 : [L2], u5, t3, i4, o4, r4, f4, e3, c3, s3), h3.base = u5.__e, u5.__u &= -161, h3.__h.length && f4.push(h3), g4 && (h3.__E = h3.__ = null);
  } catch (n4) {
    if (u5.__v = null, c3 || null != r4) {
      for (u5.__u |= c3 ? 160 : 128; e3 && 8 === e3.nodeType && e3.nextSibling; ) e3 = e3.nextSibling;
      r4[r4.indexOf(e3)] = null, u5.__e = e3;
    } else u5.__e = t3.__e, u5.__k = t3.__k;
    l.__e(n4, u5, t3);
  }
  else null == r4 && u5.__v === t3.__v ? (u5.__k = t3.__k, u5.__e = t3.__e) : u5.__e = z(t3.__e, u5, t3, i4, o4, r4, f4, c3, s3);
  (a3 = l.diffed) && a3(u5);
}
function j(n3, u5, t3) {
  u5.__d = void 0;
  for (var i4 = 0; i4 < t3.length; i4++) N(t3[i4], t3[++i4], t3[++i4]);
  l.__c && l.__c(u5, n3), n3.some(function(u6) {
    try {
      n3 = u6.__h, u6.__h = [], n3.some(function(n4) {
        n4.call(u6);
      });
    } catch (n4) {
      l.__e(n4, u6.__v);
    }
  });
}
function z(u5, t3, i4, o4, r4, f4, e3, c3, s3) {
  var a3, v3, p3, d3, _3, g4, m2, b2 = i4.props, k3 = t3.props, C3 = t3.type;
  if ("svg" === C3 ? r4 = "http://www.w3.org/2000/svg" : "math" === C3 ? r4 = "http://www.w3.org/1998/Math/MathML" : r4 || (r4 = "http://www.w3.org/1999/xhtml"), null != f4) {
    for (a3 = 0; a3 < f4.length; a3++) if ((_3 = f4[a3]) && "setAttribute" in _3 == !!C3 && (C3 ? _3.localName === C3 : 3 === _3.nodeType)) {
      u5 = _3, f4[a3] = null;
      break;
    }
  }
  if (null == u5) {
    if (null === C3) return document.createTextNode(k3);
    u5 = document.createElementNS(r4, C3, k3.is && k3), c3 && (l.__m && l.__m(t3, f4), c3 = false), f4 = null;
  }
  if (null === C3) b2 === k3 || c3 && u5.data === k3 || (u5.data = k3);
  else {
    if (f4 = f4 && n.call(u5.childNodes), b2 = i4.props || h, !c3 && null != f4) for (b2 = {}, a3 = 0; a3 < u5.attributes.length; a3++) b2[(_3 = u5.attributes[a3]).name] = _3.value;
    for (a3 in b2) if (_3 = b2[a3], "children" == a3) ;
    else if ("dangerouslySetInnerHTML" == a3) p3 = _3;
    else if (!(a3 in k3)) {
      if ("value" == a3 && "defaultValue" in k3 || "checked" == a3 && "defaultChecked" in k3) continue;
      A(u5, a3, null, _3, r4);
    }
    for (a3 in k3) _3 = k3[a3], "children" == a3 ? d3 = _3 : "dangerouslySetInnerHTML" == a3 ? v3 = _3 : "value" == a3 ? g4 = _3 : "checked" == a3 ? m2 = _3 : c3 && "function" != typeof _3 || b2[a3] === _3 || A(u5, a3, _3, b2[a3], r4);
    if (v3) c3 || p3 && (v3.__html === p3.__html || v3.__html === u5.innerHTML) || (u5.innerHTML = v3.__html), t3.__k = [];
    else if (p3 && (u5.innerHTML = ""), P(u5, y(d3) ? d3 : [d3], t3, i4, o4, "foreignObject" === C3 ? "http://www.w3.org/1999/xhtml" : r4, f4, e3, f4 ? f4[0] : i4.__k && x(i4, 0), c3, s3), null != f4) for (a3 = f4.length; a3--; ) w(f4[a3]);
    c3 || (a3 = "value", "progress" === C3 && null == g4 ? u5.removeAttribute("value") : void 0 !== g4 && (g4 !== u5[a3] || "progress" === C3 && !g4 || "option" === C3 && g4 !== b2[a3]) && A(u5, a3, g4, b2[a3], r4), a3 = "checked", void 0 !== m2 && m2 !== u5[a3] && A(u5, a3, m2, b2[a3], r4));
  }
  return u5;
}
function N(n3, u5, t3) {
  try {
    if ("function" == typeof n3) {
      var i4 = "function" == typeof n3.__u;
      i4 && n3.__u(), i4 && null == u5 || (n3.__u = n3(u5));
    } else n3.current = u5;
  } catch (n4) {
    l.__e(n4, t3);
  }
}
function V(n3, u5, t3) {
  var i4, o4;
  if (l.unmount && l.unmount(n3), (i4 = n3.ref) && (i4.current && i4.current !== n3.__e || N(i4, null, u5)), null != (i4 = n3.__c)) {
    if (i4.componentWillUnmount) try {
      i4.componentWillUnmount();
    } catch (n4) {
      l.__e(n4, u5);
    }
    i4.base = i4.__P = null;
  }
  if (i4 = n3.__k) for (o4 = 0; o4 < i4.length; o4++) i4[o4] && V(i4[o4], u5, t3 || "function" != typeof n3.type);
  t3 || w(n3.__e), n3.__c = n3.__ = n3.__e = n3.__d = void 0;
}
function q(n3, l3, u5) {
  return this.constructor(n3, u5);
}
function B(u5, t3, i4) {
  var o4, r4, f4, e3;
  l.__ && l.__(u5, t3), r4 = (o4 = "function" == typeof i4) ? null : i4 && i4.__k || t3.__k, f4 = [], e3 = [], O(t3, u5 = (!o4 && i4 || t3).__k = _(b, null, [u5]), r4 || h, h, t3.namespaceURI, !o4 && i4 ? [i4] : r4 ? null : t3.firstChild ? n.call(t3.childNodes) : null, f4, !o4 && i4 ? i4 : r4 ? r4.__e : t3.firstChild, o4, e3), j(f4, u5, e3);
}
function G(n3, l3) {
  var u5 = { __c: l3 = "__cC" + a++, __: n3, Consumer: function(n4, l4) {
    return n4.children(l4);
  }, Provider: function(n4) {
    var u6, t3;
    return this.getChildContext || (u6 = /* @__PURE__ */ new Set(), (t3 = {})[l3] = this, this.getChildContext = function() {
      return t3;
    }, this.componentWillUnmount = function() {
      u6 = null;
    }, this.shouldComponentUpdate = function(n5) {
      this.props.value !== n5.value && u6.forEach(function(n6) {
        n6.__e = true, S(n6);
      });
    }, this.sub = function(n5) {
      u6.add(n5);
      var l4 = n5.componentWillUnmount;
      n5.componentWillUnmount = function() {
        u6 && u6.delete(n5), l4 && l4.call(n5);
      };
    }), n4.children;
  } };
  return u5.Provider.__ = u5.Consumer.contextType = u5;
}
n = v.slice, l = { __e: function(n3, l3, u5, t3) {
  for (var i4, o4, r4; l3 = l3.__; ) if ((i4 = l3.__c) && !i4.__) try {
    if ((o4 = i4.constructor) && null != o4.getDerivedStateFromError && (i4.setState(o4.getDerivedStateFromError(n3)), r4 = i4.__d), null != i4.componentDidCatch && (i4.componentDidCatch(n3, t3 || {}), r4 = i4.__d), r4) return i4.__E = i4;
  } catch (l4) {
    n3 = l4;
  }
  throw n3;
} }, u = 0, t = function(n3) {
  return null != n3 && null == n3.constructor;
}, k.prototype.setState = function(n3, l3) {
  var u5;
  u5 = null != this.__s && this.__s !== this.state ? this.__s : this.__s = d({}, this.state), "function" == typeof n3 && (n3 = n3(d({}, u5), this.props)), n3 && d(u5, n3), null != n3 && this.__v && (l3 && this._sb.push(l3), S(this));
}, k.prototype.forceUpdate = function(n3) {
  this.__v && (this.__e = true, n3 && this.__h.push(n3), S(this));
}, k.prototype.render = b, i = [], r = "function" == typeof Promise ? Promise.prototype.then.bind(Promise.resolve()) : setTimeout, f = function(n3, l3) {
  return n3.__v.__b - l3.__v.__b;
}, M.__r = 0, e = 0, c = F(false), s = F(true), a = 0;

// ../../../node_modules/preact/hooks/dist/hooks.mjs
var t2;
var r2;
var u2;
var i2;
var o2 = 0;
var f2 = [];
var c2 = l;
var e2 = c2.__b;
var a2 = c2.__r;
var v2 = c2.diffed;
var l2 = c2.__c;
var m = c2.unmount;
var s2 = c2.__;
function d2(n3, t3) {
  c2.__h && c2.__h(r2, n3, o2 || t3), o2 = 0;
  var u5 = r2.__H || (r2.__H = { __: [], __h: [] });
  return n3 >= u5.__.length && u5.__.push({}), u5.__[n3];
}
function h2(n3) {
  return o2 = 1, p2(D, n3);
}
function p2(n3, u5, i4) {
  var o4 = d2(t2++, 2);
  if (o4.t = n3, !o4.__c && (o4.__ = [i4 ? i4(u5) : D(void 0, u5), function(n4) {
    var t3 = o4.__N ? o4.__N[0] : o4.__[0], r4 = o4.t(t3, n4);
    t3 !== r4 && (o4.__N = [r4, o4.__[1]], o4.__c.setState({}));
  }], o4.__c = r2, !r2.u)) {
    var f4 = function(n4, t3, r4) {
      if (!o4.__c.__H) return true;
      var u6 = o4.__c.__H.__.filter(function(n5) {
        return !!n5.__c;
      });
      if (u6.every(function(n5) {
        return !n5.__N;
      })) return !c3 || c3.call(this, n4, t3, r4);
      var i5 = false;
      return u6.forEach(function(n5) {
        if (n5.__N) {
          var t4 = n5.__[0];
          n5.__ = n5.__N, n5.__N = void 0, t4 !== n5.__[0] && (i5 = true);
        }
      }), !(!i5 && o4.__c.props === n4) && (!c3 || c3.call(this, n4, t3, r4));
    };
    r2.u = true;
    var c3 = r2.shouldComponentUpdate, e3 = r2.componentWillUpdate;
    r2.componentWillUpdate = function(n4, t3, r4) {
      if (this.__e) {
        var u6 = c3;
        c3 = void 0, f4(n4, t3, r4), c3 = u6;
      }
      e3 && e3.call(this, n4, t3, r4);
    }, r2.shouldComponentUpdate = f4;
  }
  return o4.__N || o4.__;
}
function y2(n3, u5) {
  var i4 = d2(t2++, 3);
  !c2.__s && C2(i4.__H, u5) && (i4.__ = n3, i4.i = u5, r2.__H.__h.push(i4));
}
function _2(n3, u5) {
  var i4 = d2(t2++, 4);
  !c2.__s && C2(i4.__H, u5) && (i4.__ = n3, i4.i = u5, r2.__h.push(i4));
}
function A2(n3) {
  return o2 = 5, T2(function() {
    return { current: n3 };
  }, []);
}
function T2(n3, r4) {
  var u5 = d2(t2++, 7);
  return C2(u5.__H, r4) && (u5.__ = n3(), u5.__H = r4, u5.__h = n3), u5.__;
}
function g2() {
  var n3 = d2(t2++, 11);
  if (!n3.__) {
    for (var u5 = r2.__v; null !== u5 && !u5.__m && null !== u5.__; ) u5 = u5.__;
    var i4 = u5.__m || (u5.__m = [0, 0]);
    n3.__ = "P" + i4[0] + "-" + i4[1]++;
  }
  return n3.__;
}
function j2() {
  for (var n3; n3 = f2.shift(); ) if (n3.__P && n3.__H) try {
    n3.__H.__h.forEach(z2), n3.__H.__h.forEach(B2), n3.__H.__h = [];
  } catch (t3) {
    n3.__H.__h = [], c2.__e(t3, n3.__v);
  }
}
c2.__b = function(n3) {
  r2 = null, e2 && e2(n3);
}, c2.__ = function(n3, t3) {
  n3 && t3.__k && t3.__k.__m && (n3.__m = t3.__k.__m), s2 && s2(n3, t3);
}, c2.__r = function(n3) {
  a2 && a2(n3), t2 = 0;
  var i4 = (r2 = n3.__c).__H;
  i4 && (u2 === r2 ? (i4.__h = [], r2.__h = [], i4.__.forEach(function(n4) {
    n4.__N && (n4.__ = n4.__N), n4.i = n4.__N = void 0;
  })) : (i4.__h.forEach(z2), i4.__h.forEach(B2), i4.__h = [], t2 = 0)), u2 = r2;
}, c2.diffed = function(n3) {
  v2 && v2(n3);
  var t3 = n3.__c;
  t3 && t3.__H && (t3.__H.__h.length && (1 !== f2.push(t3) && i2 === c2.requestAnimationFrame || ((i2 = c2.requestAnimationFrame) || w2)(j2)), t3.__H.__.forEach(function(n4) {
    n4.i && (n4.__H = n4.i), n4.i = void 0;
  })), u2 = r2 = null;
}, c2.__c = function(n3, t3) {
  t3.some(function(n4) {
    try {
      n4.__h.forEach(z2), n4.__h = n4.__h.filter(function(n5) {
        return !n5.__ || B2(n5);
      });
    } catch (r4) {
      t3.some(function(n5) {
        n5.__h && (n5.__h = []);
      }), t3 = [], c2.__e(r4, n4.__v);
    }
  }), l2 && l2(n3, t3);
}, c2.unmount = function(n3) {
  m && m(n3);
  var t3, r4 = n3.__c;
  r4 && r4.__H && (r4.__H.__.forEach(function(n4) {
    try {
      z2(n4);
    } catch (n5) {
      t3 = n5;
    }
  }), r4.__H = void 0, t3 && c2.__e(t3, r4.__v));
};
var k2 = "function" == typeof requestAnimationFrame;
function w2(n3) {
  var t3, r4 = function() {
    clearTimeout(u5), k2 && cancelAnimationFrame(t3), setTimeout(n3);
  }, u5 = setTimeout(r4, 100);
  k2 && (t3 = requestAnimationFrame(r4));
}
function z2(n3) {
  var t3 = r2, u5 = n3.__c;
  "function" == typeof u5 && (n3.__c = void 0, u5()), r2 = t3;
}
function B2(n3) {
  var t3 = r2;
  n3.__c = n3.__(), r2 = t3;
}
function C2(n3, t3) {
  return !n3 || n3.length !== t3.length || t3.some(function(t4, r4) {
    return t4 !== n3[r4];
  });
}
function D(n3, t3) {
  return "function" == typeof t3 ? t3(n3) : t3;
}

// packages/ui/src/styles.css
var styles_default = `/* @nebula/ui: single stylesheet. Every rule is under :host, :root (tokens only), .nb-root or an .nb- class.
   Tokens are CSS custom properties, so they inherit through shadow roots: an extension that never adopts this sheet
   still gets the shell's theme by writing var(--nb-fg), var(--nb-card), ... See docs/DESIGN.md. */
/* Cascade layers make themes swappable: the kit lives in nb-base, a theme (docs/THEMING.md) in nb-theme, and nb-theme wins whatever the
   order the sheets were adopted in or the specificity of the selectors. */
@layer nb-base, nb-theme;
@layer nb-base {
/* @tokens-start */
:root, :host, .nb-root {
  /* neutral surfaces and text */
  --nb-bg: #fafafa; --nb-card: #ffffff; --nb-sidebar: #f4f4f5; --nb-muted: #f4f4f5; --nb-hover: #f0f0f2;
  --nb-fg: #18181b; --nb-muted-fg: #52525b;
  --nb-border: #e4e4e7; --nb-border-strong: #d4d4d8; --nb-input: #8b8b95;
  /* the one accent (indigo) */
  --nb-primary: #4f46e5; --nb-primary-hover: #4338ca; --nb-primary-fg: #ffffff;
  --nb-accent: #eef2ff; --nb-accent-fg: #3730a3; --nb-link: #4338ca; --nb-ring: #6366f1;
  /* semantic tones: --nb-<tone> is text/icon colour, --nb-<tone>-bg a tint behind it, --nb-<tone>-border its edge */
  --nb-success: #15803d; --nb-success-bg: #f0fdf4; --nb-success-border: #bbf7d0;
  --nb-warning: #b45309; --nb-warning-bg: #fffbeb; --nb-warning-border: #fde68a;
  --nb-danger: #b91c1c; --nb-danger-bg: #fef2f2; --nb-danger-border: #fecaca; --nb-danger-solid: #dc2626; --nb-danger-fg: #ffffff;
  --nb-info: #0369a1; --nb-info-bg: #f0f9ff; --nb-info-border: #bae6fd;
  --nb-overlay: rgba(24,24,27,.45);
  /* categorical series for charts: 3:1 on every surface */
  --nb-series-1: #2563eb; --nb-series-2: #c2410c; --nb-series-3: #0f766e; --nb-series-4: #a16207; --nb-series-5: #be185d; --nb-series-6: #15803d; --nb-series-7: #6d28d9; --nb-series-8: #b91c1c;
  /* spacing (4px grid), radius, elevation */
  --nb-space-1: 4px; --nb-space-2: 8px; --nb-space-3: 12px; --nb-space-4: 16px; --nb-space-5: 20px; --nb-space-6: 24px; --nb-space-8: 32px; --nb-space-10: 40px;
  --nb-radius-sm: 4px; --nb-radius: 6px; --nb-radius-lg: 10px; --nb-radius-xl: 14px; --nb-radius-full: 999px;
  --nb-shadow-1: 0 1px 2px rgba(24,24,27,.06), 0 1px 1px rgba(24,24,27,.04);
  --nb-shadow-2: 0 4px 12px rgba(24,24,27,.10), 0 1px 3px rgba(24,24,27,.06);
  --nb-shadow: 0 16px 40px rgba(24,24,27,.18), 0 2px 8px rgba(24,24,27,.08);
  /* typography: system stack, a small scale, tabular numerals for data */
  --nb-font: "Inter Variable", ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif;
  --nb-mono: ui-monospace, SFMono-Regular, "SF Mono", Menlo, Consolas, "Liberation Mono", monospace;
  --nb-font-size: 14px; --nb-text-2xs: 11px; --nb-text-xs: 12px; --nb-text-sm: 13px; --nb-text-md: 14px; --nb-text-lg: 16px; --nb-text-xl: 20px; --nb-text-2xl: 24px; --nb-text-3xl: 32px;
  --nb-leading: 1.5; --nb-leading-tight: 1.25;
  /* motion and density */
  --nb-ease: cubic-bezier(.2, 0, 0, 1); --nb-ease-in: cubic-bezier(.4, 0, 1, 1); --nb-ease-spring: cubic-bezier(.34, 1.4, .64, 1); --nb-dur-1: 120ms; --nb-dur-2: 200ms; --nb-dur-3: 320ms;
  --nb-control-h: 34px; --nb-control-h-sm: 28px; --nb-control-h-lg: 40px; --nb-row-pad: 10px;
  --nb-topbar-h: 52px; --nb-sidebar-w: 248px; --nb-rail-w: 56px; --nb-splitter-w: 6px;
  color-scheme: light;
}
:root[data-theme="dark"], :host([data-theme="dark"]), .nb-root[data-theme="dark"] {
  --nb-bg: #09090b; --nb-card: #111113; --nb-sidebar: #0c0c0e; --nb-muted: #1b1b1f; --nb-hover: #1a1a1e;
  --nb-fg: #fafafa; --nb-muted-fg: #a1a1aa;
  --nb-border: #27272a; --nb-border-strong: #3f3f46; --nb-input: #71717a;
  --nb-primary: #6e71f3; --nb-primary-hover: #8285f6; --nb-primary-fg: #09090b;
  --nb-accent: #1e1b4b; --nb-accent-fg: #c7d2fe; --nb-link: #a5b4fc; --nb-ring: #818cf8;
  --nb-success: #4ade80; --nb-success-bg: #06220f; --nb-success-border: #14532d;
  --nb-warning: #fbbf24; --nb-warning-bg: #261a03; --nb-warning-border: #713f12;
  --nb-danger: #f87171; --nb-danger-bg: #2a0c0c; --nb-danger-border: #7f1d1d; --nb-danger-solid: #ef4444; --nb-danger-fg: #09090b;
  --nb-info: #38bdf8; --nb-info-bg: #072233; --nb-info-border: #0c4a6e;
  --nb-overlay: rgba(0,0,0,.65);
  /* categorical series for charts: 3:1 on every surface */
  --nb-series-1: #60a5fa; --nb-series-2: #fb923c; --nb-series-3: #2dd4bf; --nb-series-4: #facc15; --nb-series-5: #f472b6; --nb-series-6: #4ade80; --nb-series-7: #a78bfa; --nb-series-8: #f87171;
  --nb-shadow-1: 0 1px 2px rgba(0,0,0,.5);
  --nb-shadow-2: 0 4px 12px rgba(0,0,0,.5), 0 0 0 1px rgba(255,255,255,.04);
  --nb-shadow: 0 16px 40px rgba(0,0,0,.6), 0 0 0 1px rgba(255,255,255,.05);
  color-scheme: dark;
}
@media (prefers-color-scheme: dark) {
  :root:not([data-theme]), :host(:not([data-theme])), .nb-root:not([data-theme]) {
    --nb-bg: #09090b; --nb-card: #111113; --nb-sidebar: #0c0c0e; --nb-muted: #1b1b1f; --nb-hover: #1a1a1e;
    --nb-fg: #fafafa; --nb-muted-fg: #a1a1aa;
    --nb-border: #27272a; --nb-border-strong: #3f3f46; --nb-input: #71717a;
    --nb-primary: #6e71f3; --nb-primary-hover: #8285f6; --nb-primary-fg: #09090b;
    --nb-accent: #1e1b4b; --nb-accent-fg: #c7d2fe; --nb-link: #a5b4fc; --nb-ring: #818cf8;
    --nb-success: #4ade80; --nb-success-bg: #06220f; --nb-success-border: #14532d;
    --nb-warning: #fbbf24; --nb-warning-bg: #261a03; --nb-warning-border: #713f12;
    --nb-danger: #f87171; --nb-danger-bg: #2a0c0c; --nb-danger-border: #7f1d1d; --nb-danger-solid: #ef4444; --nb-danger-fg: #09090b;
    --nb-info: #38bdf8; --nb-info-bg: #072233; --nb-info-border: #0c4a6e;
    --nb-overlay: rgba(0,0,0,.65);
    /* categorical series for charts: 3:1 on every surface */
    --nb-series-1: #60a5fa; --nb-series-2: #fb923c; --nb-series-3: #2dd4bf; --nb-series-4: #facc15; --nb-series-5: #f472b6; --nb-series-6: #4ade80; --nb-series-7: #a78bfa; --nb-series-8: #f87171;
    --nb-shadow-1: 0 1px 2px rgba(0,0,0,.5);
    --nb-shadow-2: 0 4px 12px rgba(0,0,0,.5), 0 0 0 1px rgba(255,255,255,.04);
    --nb-shadow: 0 16px 40px rgba(0,0,0,.6), 0 0 0 1px rgba(255,255,255,.05);
    color-scheme: dark;
  }
}
/* density: set data-density on any ancestor (or the Root) */
:root[data-density="compact"], :host([data-density="compact"]), .nb-root[data-density="compact"], [data-density="compact"] { --nb-control-h: 28px; --nb-control-h-sm: 24px; --nb-row-pad: 5px; --nb-font-size: 13px; --nb-gap: 8px; }
:root[data-density="comfortable"], :host([data-density="comfortable"]), .nb-root[data-density="comfortable"], [data-density="comfortable"] { --nb-control-h: 38px; --nb-control-h-sm: 30px; --nb-row-pad: 14px; --nb-font-size: 14px; --nb-gap: 16px; }
@media (prefers-reduced-motion: reduce) { :root, :host, .nb-root { --nb-dur-1: 0ms; --nb-dur-2: 0ms; --nb-dur-3: 0ms; } }
/* @tokens-end */

:host, .nb-root { font-family: var(--nb-font); font-size: var(--nb-font-size); line-height: var(--nb-leading); color: var(--nb-fg); -webkit-font-smoothing: antialiased; text-size-adjust: 100%; }
.nb-root { background: var(--nb-bg); }
.nb-root, .nb-root *, .nb-root *::before, .nb-root *::after { box-sizing: border-box; }
.nb-root [hidden], :host [hidden] { display: none !important; }
.nb-sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; }
.nb-icon { flex: none; display: inline-block; vertical-align: middle; }
.nb-num, .nb-table td, .nb-stat-value { font-variant-numeric: tabular-nums; }
.nb-mono, .nb-root code, .nb-root pre { font-family: var(--nb-mono); }
.nb-root code { font-size: .92em; background: var(--nb-muted); border: 1px solid var(--nb-border); border-radius: var(--nb-radius-sm); padding: 0 4px; }
.nb-root a:not([class]) { color: var(--nb-link); text-underline-offset: 2px; }
.nb-root a:not([class]):hover { text-decoration-thickness: 2px; }
.nb-h1 { font-size: var(--nb-text-2xl); line-height: var(--nb-leading-tight); font-weight: 650; letter-spacing: -.02em; margin: 0; }
.nb-h2 { font-size: var(--nb-text-xl); line-height: var(--nb-leading-tight); font-weight: 650; letter-spacing: -.015em; margin: 0; }
.nb-h3 { font-size: var(--nb-text-lg); line-height: var(--nb-leading-tight); font-weight: 600; margin: 0; }
.nb-muted { color: var(--nb-muted-fg); }
.nb-link { color: var(--nb-link); text-underline-offset: 2px; } /* in-prose link; the class keeps it off the browser default */
/* The one quiet inline link/button: muted until hovered, never the browser default blue or purple. Use on <a> and <button> in prose and section heads. */
.nb-link-quiet { display: inline; background: none; border: 0; padding: 2px 4px; margin: 0; border-radius: var(--nb-radius-sm); font: inherit; font-size: var(--nb-text-xs); color: var(--nb-muted-fg); cursor: pointer; text-decoration: none; transition: color var(--nb-dur-1) var(--nb-ease), background var(--nb-dur-1) var(--nb-ease); }
.nb-link-quiet:hover { color: var(--nb-fg); background: var(--nb-hover); }
.nb-link-quiet:focus-visible { outline: 2px solid var(--nb-ring); outline-offset: 1px; }
.nb-link-quiet:disabled { opacity: .5; cursor: default; }

/* focus: one ring everywhere, keyboard only */
.nb-btn:focus-visible, .nb-input:focus-visible, .nb-select:focus-visible, .nb-tab:focus-visible, .nb-switch:focus-visible,
.nb-cmd-item:focus-visible, .nb-row-sel:focus-visible, .nb-nav-item:focus-visible, .nb-iconbtn:focus-visible, .nb-th-btn:focus-visible,
.nb-tabpanel:focus-visible, .nb-chat-log:focus-visible, .nb-crumbs a:focus-visible, .nb-tool summary:focus-visible, .nb-link:focus-visible,
.nb-menu-item:focus-visible, .nb-hint-btn:focus-visible, .nb-tool-link:focus-visible { outline: 2px solid var(--nb-ring); outline-offset: 2px; }

/* Button */
.nb-btn { display: inline-flex; align-items: center; justify-content: center; gap: 6px; font: inherit; font-size: var(--nb-text-sm); font-weight: 550; line-height: 1;
  height: var(--nb-control-h); padding: 0 14px; border-radius: var(--nb-radius); border: 1px solid transparent; cursor: pointer; white-space: nowrap; text-decoration: none;
  background: var(--nb-primary); color: var(--nb-primary-fg); box-shadow: var(--nb-shadow-1);
  transition: background var(--nb-dur-1) var(--nb-ease), border-color var(--nb-dur-1) var(--nb-ease), box-shadow var(--nb-dur-1) var(--nb-ease), transform var(--nb-dur-1) var(--nb-ease); }
.nb-btn:hover { background: var(--nb-primary-hover); }
.nb-btn:active { transform: translateY(.5px); }
.nb-btn:disabled, .nb-btn[aria-disabled="true"] { opacity: .5; cursor: not-allowed; transform: none; }
.nb-btn-secondary { background: var(--nb-muted); color: var(--nb-fg); border-color: var(--nb-border); box-shadow: none; }
.nb-btn-secondary:hover { background: var(--nb-hover); border-color: var(--nb-border-strong); }
.nb-btn-outline { background: var(--nb-card); color: var(--nb-fg); border-color: var(--nb-border-strong); }
.nb-btn-outline:hover { background: var(--nb-hover); }
.nb-btn-ghost { background: transparent; color: var(--nb-fg); box-shadow: none; }
.nb-btn-ghost:hover { background: var(--nb-hover); }
.nb-btn-danger { background: var(--nb-danger-solid); color: var(--nb-danger-fg); }
.nb-btn-danger:hover { background: var(--nb-danger-solid); filter: brightness(.92); }
.nb-btn-sm { height: var(--nb-control-h-sm); padding: 0 10px; font-size: var(--nb-text-xs); border-radius: var(--nb-radius-sm); }
.nb-btn-lg { height: var(--nb-control-h-lg); padding: 0 20px; font-size: var(--nb-text-md); }
.nb-btn-block { width: 100%; }
.nb-btn .nb-spinner { width: 14px; height: 14px; border-width: 2px; }
.nb-iconbtn { display: inline-flex; align-items: center; justify-content: center; width: var(--nb-control-h); height: var(--nb-control-h); padding: 0; flex: none;
  border-radius: var(--nb-radius); border: 1px solid transparent; background: transparent; color: var(--nb-muted-fg); cursor: pointer; font: inherit;
  transition: background var(--nb-dur-1) var(--nb-ease), color var(--nb-dur-1) var(--nb-ease); }
.nb-iconbtn:hover { background: var(--nb-hover); color: var(--nb-fg); }
.nb-iconbtn[aria-pressed="true"] { background: var(--nb-accent); color: var(--nb-accent-fg); }
.nb-iconbtn:disabled { opacity: .5; cursor: not-allowed; }

/* Fields */
.nb-field { display: flex; flex-direction: column; gap: 6px; min-width: 0; }
.nb-label { font-weight: 550; font-size: var(--nb-text-sm); color: var(--nb-fg); }
.nb-req { color: var(--nb-danger); margin-left: 2px; }
.nb-hint { color: var(--nb-muted-fg); font-size: var(--nb-text-xs); line-height: 1.4; }
.nb-error { color: var(--nb-danger); font-size: var(--nb-text-xs); line-height: 1.4; display: flex; gap: 4px; align-items: flex-start; }
.nb-input, .nb-select { font: inherit; font-size: var(--nb-text-md); height: var(--nb-control-h); padding: 0 10px; width: 100%; border-radius: var(--nb-radius);
  border: 1px solid var(--nb-input); background: var(--nb-card); color: var(--nb-fg); box-shadow: var(--nb-shadow-1);
  transition: border-color var(--nb-dur-1) var(--nb-ease), box-shadow var(--nb-dur-1) var(--nb-ease); }
.nb-input::placeholder { color: var(--nb-muted-fg); opacity: .8; }
.nb-input:hover, .nb-select:hover { border-color: var(--nb-muted-fg); }
.nb-input:focus, .nb-select:focus { outline: none; border-color: var(--nb-ring); box-shadow: 0 0 0 3px color-mix(in srgb, var(--nb-ring) 28%, transparent); }
.nb-input:disabled, .nb-select:disabled { opacity: .55; cursor: not-allowed; background: var(--nb-muted); }
.nb-input[aria-invalid="true"], .nb-select[aria-invalid="true"] { border-color: var(--nb-danger); }
.nb-select { appearance: none; padding-right: 30px; cursor: pointer;
  background-image: linear-gradient(45deg, transparent 50%, var(--nb-muted-fg) 50%), linear-gradient(135deg, var(--nb-muted-fg) 50%, transparent 50%);
  background-position: calc(100% - 17px) 50%, calc(100% - 12px) 50%; background-size: 5px 5px, 5px 5px; background-repeat: no-repeat; }
.nb-select-sm { height: var(--nb-control-h-sm); font-size: var(--nb-text-xs); }
.nb-check { display: flex; gap: 8px; align-items: flex-start; cursor: pointer; font-size: var(--nb-text-md); }
.nb-check input { width: 16px; height: 16px; margin: 2px 0 0; accent-color: var(--nb-primary); flex: none; }
.nb-choice { display: flex; gap: 10px; align-items: flex-start; cursor: pointer; font-size: var(--nb-text-md); }
.nb-choice-off { cursor: not-allowed; }
.nb-choice-off .nb-choice-text { opacity: .55; }
.nb-choice-text { display: flex; flex-direction: column; gap: 1px; min-width: 0; }
.nb-choice-label { font-weight: 550; line-height: 1.35; }
.nb-choice-desc { font-size: var(--nb-text-xs); color: var(--nb-muted-fg); line-height: 1.45; }
.nb-checkbox, .nb-radio { appearance: none; -webkit-appearance: none; flex: none; position: relative; width: 16px; height: 16px; margin: 1px 0 0; cursor: inherit; background: var(--nb-card); border: 1px solid var(--nb-input);
  transition: background var(--nb-dur-1) var(--nb-ease), border-color var(--nb-dur-1) var(--nb-ease); }
.nb-checkbox { border-radius: var(--nb-radius-sm); }
.nb-radio { border-radius: 50%; }
.nb-checkbox:hover:not(:disabled), .nb-radio:hover:not(:disabled) { border-color: var(--nb-primary); }
.nb-checkbox:checked, .nb-radio:checked { background: var(--nb-primary); border-color: var(--nb-primary); }
.nb-checkbox:checked::after { content: ""; position: absolute; left: 4.5px; top: 1.5px; width: 4px; height: 8px; border: solid var(--nb-primary-fg); border-width: 0 2px 2px 0; transform: rotate(45deg); }
.nb-radio:checked::after { content: ""; position: absolute; inset: 4px; border-radius: 50%; background: var(--nb-primary-fg); }
.nb-checkbox:focus-visible, .nb-radio:focus-visible { outline: 2px solid var(--nb-ring); outline-offset: 2px; }
.nb-checkbox:disabled, .nb-radio:disabled { opacity: .5; cursor: not-allowed; }
.nb-switch { appearance: none; -webkit-appearance: none; flex: none; width: 34px; height: 20px; margin: 0; border-radius: var(--nb-radius-full); cursor: pointer; position: relative;
  background: var(--nb-input); border: 0; transition: background var(--nb-dur-2) var(--nb-ease); }
.nb-switch::after { content: ""; position: absolute; top: 2px; left: 2px; width: 16px; height: 16px; border-radius: 50%; background: #fff; box-shadow: 0 1px 2px rgba(0,0,0,.3);
  transition: transform var(--nb-dur-2) var(--nb-ease); }
.nb-switch:checked { background: var(--nb-primary); }
.nb-switch:checked::after { transform: translateX(14px); background: var(--nb-primary-fg); }
.nb-switch:disabled { opacity: .5; cursor: not-allowed; }
.nb-switch-row { display: inline-flex; align-items: center; gap: 10px; cursor: pointer; font-size: var(--nb-text-sm); font-weight: 500; }
.nb-formrow { display: flex; gap: var(--nb-space-3); align-items: flex-end; flex-wrap: wrap; }
.nb-formrow > .nb-field { min-width: 12rem; }
.nb-formgrow { flex: 1; min-width: 12rem; }

/* Spinner, Skeleton */
.nb-spinner { display: inline-block; width: 18px; height: 18px; border-radius: 50%; border: 2px solid var(--nb-border-strong); border-top-color: var(--nb-primary); animation: nb-spin .7s linear infinite; flex: none; }
.nb-btn .nb-spinner { border-color: color-mix(in srgb, currentColor 30%, transparent); border-top-color: currentColor; }
@keyframes nb-spin { to { transform: rotate(360deg); } }
.nb-skeleton { display: block; height: 14px; border-radius: var(--nb-radius-sm); background: linear-gradient(90deg, var(--nb-muted) 25%, var(--nb-hover) 50%, var(--nb-muted) 75%); background-size: 200% 100%; animation: nb-shimmer 1.4s linear infinite; }
@keyframes nb-shimmer { to { background-position: -200% 0; } }
@media (prefers-reduced-motion: reduce) { .nb-spinner { animation-duration: 2.4s; } .nb-skeleton { animation: none; } }

/* Dialog, overlay */
.nb-overlay { position: fixed; inset: 0; background: var(--nb-overlay); display: flex; align-items: center; justify-content: center; z-index: 50; animation: nb-fade var(--nb-dur-2) var(--nb-ease); padding: 12px; }
.nb-dialog { background: var(--nb-card); color: var(--nb-fg); border: 1px solid var(--nb-border); border-radius: var(--nb-radius-xl);
  box-shadow: var(--nb-shadow); padding: 22px; width: min(500px, 100%); max-height: 88vh; overflow: auto; animation: nb-pop var(--nb-dur-2) var(--nb-ease); }
.nb-dialog:focus { outline: none; }
.nb-dialog-title { margin: 0 0 4px; font-size: var(--nb-text-lg); font-weight: 650; letter-spacing: -.01em; }
.nb-dialog-desc { margin: 0 0 14px; color: var(--nb-muted-fg); font-size: var(--nb-text-sm); }
.nb-dialog h3 { font-size: var(--nb-text-sm); margin: 16px 0 6px; font-weight: 600; }
.nb-dialog-actions { display: flex; justify-content: flex-end; gap: 8px; margin-top: 20px; flex-wrap: wrap; }
@keyframes nb-fade { from { opacity: 0; } }
@keyframes nb-pop { from { opacity: 0; transform: translateY(6px) scale(.98); } }
@media (prefers-reduced-motion: reduce) { .nb-overlay, .nb-dialog, .nb-toast, .nb-menu { animation: none; } }

/* Tabs */
.nb-tablist { display: flex; gap: 4px; border-bottom: 1px solid var(--nb-border); overflow-x: auto; scrollbar-width: none; }
.nb-tablist::-webkit-scrollbar { display: none; }
.nb-tab { font: inherit; font-size: var(--nb-text-md); font-weight: 500; background: none; border: 0; border-bottom: 2px solid transparent; margin-bottom: -1px; padding: 9px 12px; color: var(--nb-muted-fg); cursor: pointer; white-space: nowrap;
  transition: color var(--nb-dur-1) var(--nb-ease), border-color var(--nb-dur-1) var(--nb-ease); border-radius: var(--nb-radius-sm) var(--nb-radius-sm) 0 0; }
.nb-tab:hover { color: var(--nb-fg); }
.nb-tab[aria-selected="true"] { color: var(--nb-fg); border-bottom-color: var(--nb-primary); font-weight: 600; }
.nb-tab:disabled { opacity: .5; cursor: not-allowed; }
.nb-tabpanel { padding: 18px 0 4px; }
.nb-tablist-pill { display: inline-flex; max-width: 100%; gap: 2px; padding: 3px; background: var(--nb-muted); border: 1px solid var(--nb-border); border-radius: var(--nb-radius-lg); }
.nb-tablist-pill .nb-tab { margin: 0; border: 0; border-radius: var(--nb-radius); padding: 5px 12px; font-size: var(--nb-text-sm); white-space: nowrap; }
.nb-tablist-pill .nb-tab[aria-selected="true"] { background: var(--nb-card); box-shadow: 0 0 0 1px var(--nb-border-strong); }
.nb-tabpanel:focus { outline: none; }

/* Table */
.nb-table { width: 100%; border-collapse: separate; border-spacing: 0; font-size: var(--nb-text-md); }
.nb-table th, .nb-table td { text-align: left; padding: var(--nb-row-pad) 14px; border-bottom: 1px solid var(--nb-border); vertical-align: middle; }
.nb-table th { color: var(--nb-muted-fg); font-weight: 550; font-size: var(--nb-text-xs); letter-spacing: .02em; background: var(--nb-muted); white-space: nowrap; position: sticky; top: 0; z-index: 1; }
.nb-table tbody tr:last-child td { border-bottom: 0; }
.nb-table tbody tr { transition: background var(--nb-dur-1) var(--nb-ease); }
.nb-table tbody tr:hover { background: var(--nb-hover); }
.nb-table tr[aria-selected="true"] { background: var(--nb-accent); }
.nb-table caption { text-align: left; }
.nb-th-btn { font: inherit; color: inherit; background: none; border: 0; padding: 0; cursor: pointer; font-weight: inherit; }
.nb-th-btn:hover { color: var(--nb-fg); }
.nb-dt-scroll, .nb-tablewrap { overflow: auto; border: 1px solid var(--nb-border); border-radius: var(--nb-radius-lg); position: relative; background: var(--nb-card); box-shadow: var(--nb-shadow-1); }
.nb-dt-spacer td { padding: 0; border: 0; }
.nb-cell-sub { display: block; font-size: var(--nb-text-xs); color: var(--nb-muted-fg); margin-top: 1px; }

/* Badge */
.nb-badge { display: inline-flex; align-items: center; gap: 5px; padding: 1px 8px; border-radius: var(--nb-radius-full); font-size: var(--nb-text-xs); font-weight: 550; line-height: 18px; white-space: nowrap;
  background: var(--nb-muted); color: var(--nb-fg); border: 1px solid var(--nb-border); }
.nb-badge-primary { background: var(--nb-accent); color: var(--nb-accent-fg); border-color: transparent; }
.nb-badge-success { background: var(--nb-success-bg); color: var(--nb-success); border-color: var(--nb-success-border); }
.nb-badge-warning { background: var(--nb-warning-bg); color: var(--nb-warning); border-color: var(--nb-warning-border); }
.nb-badge-danger { background: var(--nb-danger-bg); color: var(--nb-danger); border-color: var(--nb-danger-border); }
.nb-badge-info { background: var(--nb-info-bg); color: var(--nb-info); border-color: var(--nb-info-border); }
.nb-badge-dot::before { content: ""; width: 6px; height: 6px; border-radius: 50%; background: currentColor; }

/* Card */
.nb-card { background: var(--nb-card); border: 1px solid var(--nb-border); border-radius: var(--nb-radius-lg); color: var(--nb-fg); box-shadow: var(--nb-shadow-1); }
.nb-card-header { padding: 12px 16px; border-bottom: 1px solid var(--nb-border); font-weight: 600; display: flex; align-items: center; gap: 8px; }
.nb-card-body { padding: 14px 16px; }
.nb-card-footer { padding: 10px 16px; border-top: 1px solid var(--nb-border); display: flex; gap: 8px; justify-content: flex-end; }

/* Tooltip */
.nb-tip-wrap { position: relative; display: inline-flex; }
.nb-tip { position: absolute; bottom: calc(100% + 6px); left: 50%; transform: translateX(-50%); background: var(--nb-fg); color: var(--nb-bg);
  padding: 4px 8px; border-radius: var(--nb-radius-sm); font-size: var(--nb-text-xs); font-weight: 500; white-space: nowrap; z-index: 60; pointer-events: none; box-shadow: var(--nb-shadow-2); }

/* Toast */
.nb-toasts { position: fixed; right: 16px; bottom: 16px; display: flex; flex-direction: column; gap: 8px; z-index: 70; max-width: calc(100vw - 32px); }
.nb-toast { background: var(--nb-card); color: var(--nb-fg); border: 1px solid var(--nb-border); border-radius: var(--nb-radius-lg); box-shadow: var(--nb-shadow-2);
  padding: 10px 10px 10px 12px; width: 340px; max-width: 100%; display: flex; gap: 10px; align-items: flex-start; font-size: var(--nb-text-sm); animation: nb-pop var(--nb-dur-2) var(--nb-ease); }
.nb-toast .nb-icon { margin-top: 1px; color: var(--nb-info); }
.nb-toast-success .nb-icon, .nb-toast[data-level="success"] .nb-icon { color: var(--nb-success); }
.nb-toast-error .nb-icon, .nb-toast[data-level="error"] .nb-icon { color: var(--nb-danger); }
.nb-toast[data-level="warning"] .nb-icon { color: var(--nb-warning); }
.nb-toast-body { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.nb-toast-title { font-weight: 600; }

/* Alert */
.nb-alert { display: flex; gap: 10px; align-items: flex-start; border: 1px solid var(--nb-border); border-radius: var(--nb-radius-lg); padding: 10px 14px; margin: 8px 0; font-size: var(--nb-text-md);
  background: var(--nb-muted); color: var(--nb-fg); }
.nb-alert > .nb-icon { margin-top: 2px; }
.nb-alert-body { flex: 1; min-width: 0; }
.nb-alert-title { font-weight: 600; display: block; }
.nb-alert-info { background: var(--nb-info-bg); border-color: var(--nb-info-border); } .nb-alert-info > .nb-icon { color: var(--nb-info); }
.nb-alert-success { background: var(--nb-success-bg); border-color: var(--nb-success-border); } .nb-alert-success > .nb-icon { color: var(--nb-success); }
.nb-alert-warning { background: var(--nb-warning-bg); border-color: var(--nb-warning-border); } .nb-alert-warning > .nb-icon { color: var(--nb-warning); }
.nb-alert-danger { background: var(--nb-danger-bg); border-color: var(--nb-danger-border); } .nb-alert-danger > .nb-icon { color: var(--nb-danger); }

/* Command palette */
.nb-cmd { background: var(--nb-card); color: var(--nb-fg); border: 1px solid var(--nb-border); border-radius: var(--nb-radius-xl); box-shadow: var(--nb-shadow);
  width: min(580px, 100%); overflow: hidden; align-self: flex-start; margin-top: 12vh; animation: nb-pop var(--nb-dur-2) var(--nb-ease); }
.nb-cmd-search { display: flex; align-items: center; gap: 10px; padding: 0 14px; border-bottom: 1px solid var(--nb-border); color: var(--nb-muted-fg); }
.nb-cmd .nb-input { border: 0; box-shadow: none; border-radius: 0; height: 48px; padding: 0; background: transparent; font-size: var(--nb-text-lg); }
.nb-cmd .nb-input:focus { box-shadow: none; }
.nb-cmd-list { list-style: none; margin: 0; padding: 6px; max-height: 340px; overflow: auto; }
.nb-cmd-item { padding: 9px 10px; border-radius: var(--nb-radius); cursor: pointer; display: flex; justify-content: space-between; gap: 12px; align-items: center; font-size: var(--nb-text-md); }
.nb-cmd-item > span:first-child { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.nb-cmd-item[aria-selected="true"] { background: var(--nb-accent); color: var(--nb-accent-fg); }
.nb-cmd-item[aria-selected="true"] .nb-hint { color: inherit; opacity: .85; }
.nb-cmd-empty { padding: 20px; color: var(--nb-muted-fg); text-align: center; }
.nb-cmd-foot { display: flex; gap: 14px; align-items: center; padding: 8px 14px; border-top: 1px solid var(--nb-border); background: var(--nb-muted); color: var(--nb-muted-fg); font-size: var(--nb-text-xs); }
.nb-cmd-foot span { display: inline-flex; gap: 5px; align-items: center; }
.nb-kbd { display: inline-flex; align-items: center; justify-content: center; min-width: 20px; height: 20px; padding: 0 5px; font: 500 11px/1 var(--nb-font); color: var(--nb-muted-fg);
  background: var(--nb-card); border: 1px solid var(--nb-border-strong); border-bottom-width: 2px; border-radius: var(--nb-radius-sm); }

/* Panel (chart frame) */
.nb-panel { display: flex; flex-direction: column; background: var(--nb-card); border: 1px solid var(--nb-border); border-radius: var(--nb-radius-lg); color: var(--nb-fg); min-height: 0; box-shadow: var(--nb-shadow-1); }
.nb-panel-head { display: flex; align-items: center; gap: 8px; padding: 10px 14px; border-bottom: 1px solid var(--nb-border); }
.nb-panel-title { font-weight: 600; flex: 1; margin: 0; font-size: var(--nb-text-md); }
.nb-panel-body { flex: 1; min-height: 120px; padding: 10px; position: relative; overflow: auto; }
.nb-panel-state { display: flex; align-items: center; justify-content: center; gap: 8px; height: 100%; color: var(--nb-muted-fg); text-align: center; }
.nb-panel-state.nb-bad { color: var(--nb-danger); }

/* App chrome primitives: AppShell, Sidebar, TopBar, PageHeader, Breadcrumbs, EmptyState, Stat, Toolbar, Avatar, Menu */
.nb-app { display: grid; grid-template-columns: var(--nb-nav-cur, var(--nb-sidebar-w)) minmax(0, 1fr); min-height: 100vh; min-height: 100dvh; background: var(--nb-bg); color: var(--nb-fg); }
.nb-app-main { display: flex; flex-direction: column; min-width: 0; }
.nb-sidebar { background: var(--nb-sidebar); border-right: 1px solid var(--nb-border); display: flex; flex-direction: column; padding: 12px 10px; gap: 4px; position: sticky; top: 0; height: 100vh; height: 100dvh; overflow-y: auto; }
.nb-brand { display: flex; align-items: center; gap: 10px; margin: 0; padding: 6px 8px 10px; font-size: var(--nb-text-lg); font-weight: 650; letter-spacing: -.01em; color: var(--nb-fg); }
.nb-brand-mark { width: 26px; height: 26px; border-radius: 8px; flex: none; display: inline-flex; align-items: center; justify-content: center; color: #fff;
  background: radial-gradient(circle at 30% 25%, #a5b4fc 0, #6366f1 45%, #4338ca 100%); box-shadow: 0 1px 2px rgba(67,56,202,.45), inset 0 0 0 1px rgba(255,255,255,.18); }
.nb-tenant { display: flex; align-items: center; justify-content: space-between; gap: 8px; margin: 0 2px 8px; padding: 6px 8px; border: 1px solid var(--nb-border); border-radius: var(--nb-radius); background: var(--nb-card); font-size: var(--nb-text-xs); color: var(--nb-muted-fg); }
.nb-tenant strong { color: var(--nb-fg); font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.nb-nav-label { margin: 12px 8px 4px; font-size: 11px; font-weight: 600; letter-spacing: .06em; text-transform: uppercase; color: var(--nb-muted-fg); }
.nb-nav-list { display: grid; gap: 2px; }
.nb-nav-item { display: flex; align-items: center; gap: 10px; padding: 0 10px; height: 34px; border-radius: var(--nb-radius); color: var(--nb-muted-fg); text-decoration: none; font-size: var(--nb-text-md); font-weight: 500;
  transition: background var(--nb-dur-1) var(--nb-ease), color var(--nb-dur-1) var(--nb-ease); }
.nb-nav-item:hover { background: var(--nb-hover); color: var(--nb-fg); }
.nb-nav-item[aria-current="page"] { background: var(--nb-accent); color: var(--nb-accent-fg); font-weight: 600; }
.nb-nav-item > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.nb-sidebar-foot { margin-top: auto; padding-top: 10px; border-top: 1px solid var(--nb-border); }
.nb-user { display: flex; align-items: center; gap: 10px; padding: 6px 4px; }
.nb-user-meta { min-width: 0; flex: 1; }
.nb-user-name { font-size: var(--nb-text-sm); font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--nb-fg); }
.nb-user-role { font-size: var(--nb-text-xs); color: var(--nb-muted-fg); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.nb-avatar { display: inline-flex; align-items: center; justify-content: center; width: 30px; height: 30px; flex: none; border-radius: 50%; font-size: 12px; font-weight: 650; letter-spacing: .02em;
  background: var(--nb-accent); color: var(--nb-accent-fg); border: 1px solid color-mix(in srgb, var(--nb-primary) 25%, transparent); user-select: none; }
.nb-avatar-sm { width: 24px; height: 24px; font-size: 10px; } .nb-avatar-lg { width: 40px; height: 40px; font-size: 14px; }
.nb-topbar { position: sticky; top: 0; z-index: 20; display: flex; align-items: center; gap: 8px; height: var(--nb-topbar-h); padding: 0 16px; border-bottom: 1px solid var(--nb-border);
  background: color-mix(in srgb, var(--nb-bg) 86%, transparent); backdrop-filter: saturate(1.4) blur(8px); }
.nb-topbar-grow { flex: 1; min-width: 0; }
.nb-search-hint { display: inline-flex; align-items: center; gap: 8px; height: 32px; min-width: 220px; padding: 0 8px 0 10px; border: 1px solid var(--nb-border-strong); border-radius: var(--nb-radius);
  background: var(--nb-card); color: var(--nb-muted-fg); font: inherit; font-size: var(--nb-text-sm); cursor: pointer; box-shadow: var(--nb-shadow-1); }
.nb-search-hint:hover { border-color: var(--nb-input); color: var(--nb-fg); }
.nb-search-hint:focus-visible { outline: 2px solid var(--nb-ring); outline-offset: 2px; }
.nb-search-hint .nb-grow { flex: 1; text-align: left; }
.nb-crumbs { min-width: 0; }
.nb-crumbs ol { display: flex; align-items: center; gap: 4px; margin: 0; padding: 0; list-style: none; font-size: var(--nb-text-md); white-space: nowrap; overflow: hidden; }
.nb-crumbs li { display: inline-flex; align-items: center; gap: 4px; min-width: 0; color: var(--nb-muted-fg); }
.nb-crumbs a { color: var(--nb-muted-fg); text-decoration: none; border-radius: var(--nb-radius-sm); }
.nb-crumbs a:hover { color: var(--nb-fg); text-decoration: underline; }
.nb-crumbs [aria-current="page"] { color: var(--nb-fg); font-weight: 600; overflow: hidden; text-overflow: ellipsis; }
.nb-crumbs .nb-icon { color: var(--nb-border-strong); }
.nb-main { padding: 28px 32px 48px; min-width: 0; width: 100%; max-width: 1200px; margin: 0 auto; flex: 1; }
.nb-page-head { display: flex; align-items: flex-start; gap: 16px; justify-content: space-between; flex-wrap: wrap; margin-bottom: 22px; }
.nb-page-head > div:first-child { min-width: 0; flex: 1 1 18rem; }
.nb-page-title { margin: 0; font-size: var(--nb-text-2xl); line-height: var(--nb-leading-tight); font-weight: 650; letter-spacing: -.02em; }
.nb-page-desc { margin: 6px 0 0; color: var(--nb-muted-fg); font-size: var(--nb-text-md); max-width: 60ch; }
.nb-page-actions { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; }
.nb-toolbar { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; padding: 8px; border: 1px solid var(--nb-border); border-radius: var(--nb-radius-lg); background: var(--nb-card); box-shadow: var(--nb-shadow-1); }
.nb-toolbar-sep { width: 1px; align-self: stretch; background: var(--nb-border); margin: 2px 4px; }
.nb-empty { display: flex; flex-direction: column; align-items: center; text-align: center; gap: 6px; padding: 44px 20px; border: 1px dashed var(--nb-border-strong); border-radius: var(--nb-radius-lg); background: var(--nb-card); }
.nb-empty-icon { width: 44px; height: 44px; border-radius: 12px; display: inline-flex; align-items: center; justify-content: center; background: var(--nb-accent); color: var(--nb-accent-fg); margin-bottom: 6px; }
.nb-empty-danger .nb-empty-icon { background: var(--nb-danger-bg); color: var(--nb-danger); }
.nb-empty-title { margin: 0; font-size: var(--nb-text-lg); font-weight: 650; }
.nb-empty-desc { margin: 0; color: var(--nb-muted-fg); max-width: 46ch; }
.nb-empty-actions { display: flex; gap: 8px; margin-top: 12px; flex-wrap: wrap; justify-content: center; }
.nb-stat { background: var(--nb-card); border: 1px solid var(--nb-border); border-radius: var(--nb-radius-lg); padding: 14px 16px; box-shadow: var(--nb-shadow-1); }
.nb-stat-label { color: var(--nb-muted-fg); font-size: var(--nb-text-sm); font-weight: 500; }
.nb-stat-value { font-size: var(--nb-text-2xl); font-weight: 650; letter-spacing: -.02em; line-height: 1.2; margin-top: 4px; }
.nb-stat-delta { font-size: var(--nb-text-xs); font-weight: 600; margin-top: 4px; color: var(--nb-muted-fg); }
.nb-stat-delta[data-tone="success"] { color: var(--nb-success); } .nb-stat-delta[data-tone="danger"] { color: var(--nb-danger); }
.nb-menu-wrap { position: relative; display: inline-flex; }
.nb-menu { position: absolute; right: 0; top: calc(100% + 6px); min-width: 180px; z-index: 40; padding: 4px; background: var(--nb-card); border: 1px solid var(--nb-border); border-radius: var(--nb-radius-lg); box-shadow: var(--nb-shadow-2); animation: nb-pop var(--nb-dur-1) var(--nb-ease); }
.nb-menu-item { display: flex; width: 100%; align-items: center; gap: 8px; padding: 7px 10px; border: 0; border-radius: var(--nb-radius); background: none; color: var(--nb-fg); font: inherit; font-size: var(--nb-text-sm); cursor: pointer; text-align: left; }
.nb-menu-item:hover, .nb-menu-item[aria-checked="true"] { background: var(--nb-hover); }
.nb-menu-label { padding: 6px 10px 4px; font-size: 11px; font-weight: 600; letter-spacing: .05em; text-transform: uppercase; color: var(--nb-muted-fg); }
.nb-menu-sep { height: 1px; background: var(--nb-border); margin: 4px -4px; }
.nb-navtoggle { display: none; }
.nb-scrim { display: none; }
/* Navigation modes (layout.nav.*): expanded (default), rail (icons only) and hidden. Narrow screens use the drawer instead. */
@media (min-width: 861px) {
  .nb-app[data-nav="hidden"] > .nb-sidebar { display: none; }
  .nb-app[data-nav="rail"] > .nb-sidebar { padding-inline: 8px; overflow-x: hidden; }
  .nb-app[data-nav="rail"] .nb-nav-item { justify-content: center; padding: 0; }
  .nb-app[data-nav="rail"] .nb-nav-item > span, .nb-app[data-nav="rail"] .nb-tenant, .nb-app[data-nav="rail"] .nb-nav-label, .nb-app[data-nav="rail"] .nb-brand { font-size: 0; gap: 0; }
  .nb-app[data-nav="rail"] .nb-nav-item > span, .nb-app[data-nav="rail"] .nb-tenant { display: none; }
  .nb-app[data-nav="rail"] .nb-brand { justify-content: center; padding-inline: 0; }
  .nb-app[data-nav="rail"] .nb-nav-label { height: 1px; margin: 8px 6px; background: var(--nb-border); }
}
/* Split panes: bar between two panes; the bar is the ARIA separator. */
.nb-split { display: flex; min-width: 0; min-height: 0; height: 100%; container-type: inline-size; }
.nb-split-h { flex-direction: column; }
.nb-split-pane { min-width: 0; min-height: 0; overflow: auto; }
.nb-split-rest { flex: 1 1 0; }
.nb-split-bar { flex: none; position: relative; background: var(--nb-border); touch-action: none; }
.nb-split-v > .nb-split-bar { width: 1px; margin-inline: calc(var(--nb-splitter-w) / 2 - .5px); cursor: col-resize; }
.nb-split-h > .nb-split-bar { height: 1px; margin-block: calc(var(--nb-splitter-w) / 2 - .5px); cursor: row-resize; }
.nb-split-bar::before { content: ""; position: absolute; inset: 0; }
.nb-split-v > .nb-split-bar::before { inset: 0 calc(var(--nb-splitter-w) / -2); }
.nb-split-h > .nb-split-bar::before { inset: calc(var(--nb-splitter-w) / -2) 0; }
.nb-split-bar:hover, .nb-split-bar[data-dragging="true"] { background: var(--nb-ring); }
.nb-split-bar:focus-visible { outline: 2px solid var(--nb-ring); outline-offset: 1px; background: var(--nb-ring); }
.nb-split[data-collapsed="true"] > .nb-split-bar { background: var(--nb-border-strong); cursor: pointer; }
@container (max-width: 560px) { .nb-split-v { flex-direction: column; } .nb-split-v > .nb-split-bar { width: auto; height: 1px; margin: calc(var(--nb-splitter-w) / 2 - .5px) 0; cursor: row-resize; } .nb-split-v > .nb-split-sized { width: auto !important; flex-basis: auto !important; max-height: 50%; } }
@media (max-width: 860px) {
  .nb-app { grid-template-columns: minmax(0, 1fr); }
  .nb-sidebar { position: fixed; z-index: 45; inset: 0 auto 0 0; width: min(288px, 86vw); transform: translateX(-102%); transition: transform var(--nb-dur-2) var(--nb-ease); box-shadow: var(--nb-shadow); }
  .nb-app[data-nav-open="true"] .nb-sidebar { transform: none; }
  .nb-app[data-nav-open="true"] .nb-scrim { display: block; position: fixed; inset: 0; z-index: 44; background: var(--nb-overlay); }
  .nb-navtoggle { display: inline-flex; }
  .nb-main { padding: 20px 16px 40px; }
  .nb-search-hint { min-width: 0; }
  .nb-search-hint .nb-kbd { display: none; }
  .nb-search-hint .nb-grow { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; } /* icon only, name kept for assistive tech */
  .nb-search-hint { width: var(--nb-control-h); padding: 0; justify-content: center; }
  .nb-page-title { font-size: 22px; }
  .nb-crumbs li:not(:last-child) { display: none; }
}

/* Chat, tool calls, approvals */
.nb-chat { display: flex; flex-direction: column; height: 100%; min-height: 0; background: var(--nb-bg); color: var(--nb-fg); }
.nb-chat-log { flex: 1; overflow: auto; padding: 14px; display: flex; flex-direction: column; gap: 12px; }
.nb-chat-log:focus { outline: none; }
.nb-chat-log:focus-visible { outline: 2px solid var(--nb-ring); outline-offset: -2px; }
.nb-chat-empty { margin: auto; text-align: center; color: var(--nb-muted-fg); max-width: 34ch; display: flex; flex-direction: column; gap: 6px; align-items: center; font-size: var(--nb-text-sm); }
.nb-chat-empty strong { color: var(--nb-fg); font-size: var(--nb-text-md); }
.nb-chat-empty-mark { width: 40px; height: 40px; border-radius: 12px; display: inline-flex; align-items: center; justify-content: center; background: var(--nb-accent); color: var(--nb-accent-fg); margin-bottom: 4px; }
.nb-chat-suggest { list-style: none; margin: 12px 0 0; padding: 0; display: grid; gap: 6px; width: min(26rem, 100%); }
.nb-chat-suggestion { width: 100%; display: flex; align-items: center; justify-content: space-between; gap: 10px; text-align: left; font: inherit; font-size: var(--nb-text-sm); color: var(--nb-fg); padding: 9px 12px; border: 1px solid var(--nb-border); border-radius: var(--nb-radius-lg); background: var(--nb-card); cursor: pointer; transition: border-color var(--nb-dur-1) var(--nb-ease), background var(--nb-dur-1) var(--nb-ease); }
.nb-chat-suggestion .nb-icon { color: var(--nb-muted-fg); }
.nb-chat-suggestion:hover:not(:disabled) { border-color: var(--nb-border-strong); background: var(--nb-hover); }
.nb-chat-suggestion:focus-visible { outline: 2px solid var(--nb-ring); outline-offset: 2px; }
.nb-msg { max-width: 88%; padding: 8px 12px; border-radius: 14px; white-space: pre-wrap; overflow-wrap: anywhere; line-height: 1.5; }
.nb-msg-user { align-self: flex-end; background: var(--nb-primary); color: var(--nb-primary-fg); border-bottom-right-radius: 4px; }
.nb-msg-agent { align-self: flex-start; background: var(--nb-card); border: 1px solid var(--nb-border); border-bottom-left-radius: 4px; box-shadow: var(--nb-shadow-1); }
.nb-chat-form { display: grid; gap: 6px; padding: 12px; border-top: 1px solid var(--nb-border); background: var(--nb-card); }
.nb-chat-compose { display: flex; align-items: flex-end; gap: 8px; padding: 6px 6px 6px 12px; border: 1px solid var(--nb-border-strong); border-radius: var(--nb-radius-lg); background: var(--nb-bg); transition: border-color var(--nb-dur-1) var(--nb-ease), box-shadow var(--nb-dur-1) var(--nb-ease); }
.nb-chat-compose:focus-within { border-color: var(--nb-ring); box-shadow: 0 0 0 3px color-mix(in srgb, var(--nb-ring) 20%, transparent); }
.nb-chat-input { flex: 1; min-width: 0; resize: none; border: 0; outline: none; background: transparent; color: var(--nb-fg); font: inherit; line-height: 1.5; padding: 5px 0; max-height: 168px; }
.nb-chat-input::placeholder { color: var(--nb-muted-fg); }
.nb-chat-hint { font-size: var(--nb-text-2xs); color: var(--nb-muted-fg); padding-left: 2px; }
.nb-chat-hint .nb-kbd { font-size: inherit; }
@media (pointer: coarse) { .nb-chat-hint { display: none; } }
.nb-chat-usage { color: var(--nb-muted-fg); font-size: var(--nb-text-xs); align-self: center; font-variant-numeric: tabular-nums; }
.nb-caret { display: inline-block; width: 7px; height: 1em; vertical-align: text-bottom; background: currentColor; margin-left: 2px; animation: nb-blink 1s steps(2) infinite; }
@keyframes nb-blink { 50% { opacity: 0; } }
@media (prefers-reduced-motion: reduce) { .nb-caret { animation: none; } }
.nb-tool { align-self: stretch; border: 1px solid var(--nb-border); border-radius: var(--nb-radius-lg); background: var(--nb-card); overflow: hidden; }
.nb-tool summary { cursor: pointer; padding: 8px 12px; display: flex; gap: 8px; align-items: center; font-size: var(--nb-text-sm); list-style: none; }
.nb-tool summary::-webkit-details-marker { display: none; }
.nb-tool summary::before { content: ""; width: 6px; height: 6px; border-right: 1.5px solid var(--nb-muted-fg); border-bottom: 1.5px solid var(--nb-muted-fg); transform: rotate(-45deg); transition: transform var(--nb-dur-1) var(--nb-ease); flex: none; }
.nb-tool[open] summary::before { transform: rotate(45deg); }
.nb-tool summary .nb-badge { margin-left: auto; }
.nb-tool-ico { width: 22px; height: 22px; border-radius: 6px; display: inline-flex; align-items: center; justify-content: center; background: var(--nb-muted); color: var(--nb-muted-fg); flex: none; }
.nb-tool-name { font-family: var(--nb-mono); font-size: var(--nb-text-xs); font-weight: 550; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.nb-tool summary:hover { background: var(--nb-hover); }
.nb-tool pre { margin: 0; padding: 8px 12px; font-family: var(--nb-mono); font-size: var(--nb-text-xs); line-height: 1.5; overflow: auto; border-top: 1px solid var(--nb-border); white-space: pre-wrap; background: var(--nb-muted); }
.nb-approval { align-self: stretch; border: 1px solid var(--nb-warning-border); border-left: 3px solid var(--nb-warning); border-radius: var(--nb-radius-lg); padding: 12px 14px; background: var(--nb-card); display: grid; gap: 8px; box-shadow: var(--nb-shadow-1); }
.nb-approval[data-decision="approved"] { border-color: var(--nb-success-border); border-left-color: var(--nb-success); }
.nb-approval[data-decision="denied"] { border-color: var(--nb-danger-border); border-left-color: var(--nb-danger); }
.nb-approval-head { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; font-size: var(--nb-text-sm); }
.nb-approval-head .nb-icon { color: var(--nb-warning); }
.nb-approval-ico { width: 28px; height: 28px; border-radius: 8px; display: inline-flex; align-items: center; justify-content: center; background: var(--nb-warning-bg); flex: none; }
.nb-approval-title { display: flex; flex-direction: column; min-width: 0; gap: 1px; }
.nb-approval-title code { font-size: var(--nb-text-xs); background: none; border: 0; padding: 0; color: var(--nb-muted-fg); overflow-wrap: anywhere; }
.nb-approval-session { margin-left: auto; }
.nb-approval pre { margin: 0; font-family: var(--nb-mono); font-size: var(--nb-text-xs); line-height: 1.55; background: var(--nb-muted); padding: 8px 10px; border-radius: var(--nb-radius); overflow: auto; white-space: pre-wrap; border: 1px solid var(--nb-border); }
.nb-approval summary { cursor: pointer; font-size: var(--nb-text-xs); color: var(--nb-muted-fg); font-weight: 550; }
.nb-approval-actions { display: flex; gap: 8px; flex-wrap: wrap; }
.nb-cite { font-size: 11px; vertical-align: super; line-height: 0; }
.nb-cite a, .nb-cite button { color: var(--nb-link); font: inherit; background: none; border: 0; padding: 0 1px; cursor: pointer; text-decoration: none; }

/* ---- X21 polish: flatter controls, quiet destructive actions, designed navigation states, palette v2, purposeful motion (docs/DESIGN.md) ---- */
:host, .nb-root { font-optical-sizing: auto; letter-spacing: -.003em; }
.nb-btn { box-shadow: inset 0 1px 0 rgba(255,255,255,.12), 0 1px 1px rgba(24,24,27,.08); }
.nb-btn-secondary, .nb-btn-outline, .nb-btn-ghost { box-shadow: none; }
.nb-btn-quiet-danger { background: transparent; color: var(--nb-danger); border-color: var(--nb-border-strong); box-shadow: none; }
.nb-btn-quiet-danger:hover { background: var(--nb-danger-bg); border-color: var(--nb-danger-border); }
.nb-input, .nb-select { box-shadow: none; }
.nb-input:hover, .nb-select:hover { border-color: var(--nb-fg); }
.nb-page-title { font-size: var(--nb-text-2xl); font-weight: 650; letter-spacing: -.025em; }
.nb-page-head { margin-bottom: 20px; }
.nb-table th { background: transparent; text-transform: uppercase; font-size: var(--nb-text-2xs); letter-spacing: .06em; font-weight: 600; border-bottom-color: var(--nb-border-strong); }
.nb-table td { font-size: var(--nb-text-sm); }
.nb-table tbody tr:hover { background: color-mix(in srgb, var(--nb-hover) 70%, transparent); }
.nb-dt-scroll, .nb-tablewrap, .nb-card, .nb-panel, .nb-stat, .nb-toolbar { box-shadow: none; }
.nb-empty { border-style: solid; border-color: var(--nb-border); background: radial-gradient(120% 90% at 50% 0%, color-mix(in srgb, var(--nb-primary) 7%, var(--nb-card)) 0%, var(--nb-card) 62%); padding: 48px 24px; }
.nb-empty-icon { width: 40px; height: 40px; border-radius: 12px; box-shadow: 0 0 0 6px color-mix(in srgb, var(--nb-primary) 8%, transparent); margin-bottom: 10px; }
.nb-empty-title { font-size: var(--nb-text-md); }
.nb-empty-desc { font-size: var(--nb-text-sm); }
/* navigation: resting items are neutral, the current one is marked twice (tint and bar) */
.nb-sidebar { gap: 2px; padding: 12px 8px; }
.nb-tenant { background: transparent; border-color: transparent; padding: 4px 8px; margin-bottom: 6px; font-size: var(--nb-text-xs); }
.nb-tenant::before { content: ""; width: 8px; height: 8px; border-radius: 3px; background: linear-gradient(135deg, var(--nb-series-3), var(--nb-series-1)); flex: none; }
.nb-tenant { justify-content: flex-start; } .nb-tenant strong { margin-left: auto; }
.nb-nav-label { font-size: var(--nb-text-2xs); letter-spacing: .08em; margin-top: 16px; }
.nb-nav-item { height: 32px; font-size: var(--nb-text-sm); position: relative; }
.nb-nav-item .nb-icon { opacity: .75; transition: opacity var(--nb-dur-1) var(--nb-ease); }
.nb-nav-item:hover .nb-icon, .nb-nav-item[aria-current="page"] .nb-icon { opacity: 1; }
.nb-nav-item[aria-current="page"] { background: var(--nb-accent); }
.nb-nav-item[aria-current="page"]::before { content: ""; position: absolute; left: -8px; top: 7px; bottom: 7px; width: 3px; border-radius: 0 3px 3px 0; background: var(--nb-primary); }
.nb-topbar { height: var(--nb-topbar-h); }
.nb-search-hint { background: var(--nb-muted); border-color: var(--nb-border); box-shadow: none; min-width: 260px; }
@media (max-width: 860px) { .nb-search-hint { min-width: 0; } }
.nb-search-hint:hover { background: var(--nb-card); border-color: var(--nb-border-strong); }
.nb-menu { animation: nb-pop var(--nb-dur-1) var(--nb-ease); transform-origin: top right; }
.nb-menu-item { font-size: var(--nb-text-sm); }
.nb-menu-item[aria-checked="true"]::after { content: ""; margin-left: auto; width: 6px; height: 6px; border-radius: 50%; background: var(--nb-primary); }
/* motion: pages rise in, lists stagger lightly; nothing loops except spinners */
/* transform only: a fade would put text at partial opacity while axe or a screenshot measures contrast */
@keyframes nb-rise { from { transform: translateY(6px); } }
.nb-main > * { animation: nb-rise var(--nb-dur-3) var(--nb-ease) both; }
.nb-stagger > * { animation: nb-rise var(--nb-dur-3) var(--nb-ease) both; }
.nb-stagger > *:nth-child(2) { animation-delay: 30ms; } .nb-stagger > *:nth-child(3) { animation-delay: 60ms; } .nb-stagger > *:nth-child(4) { animation-delay: 90ms; }
.nb-stagger > *:nth-child(n+5) { animation-delay: 120ms; }
@media (prefers-reduced-motion: reduce) { .nb-main > *, .nb-stagger > * { animation: none; } }
}
/* Navigation resize bar (shell): a fixed hit area on the nav's edge, a hairline in the middle. */
.nb-nav-bar { position: fixed; top: 0; bottom: 0; left: calc(var(--nb-nav-cur, var(--nb-sidebar-w)) - var(--nb-splitter-w) / 2); width: var(--nb-splitter-w); z-index: 46; cursor: col-resize; touch-action: none;
  background: linear-gradient(transparent, transparent) center / 2px 100% no-repeat; }
.nb-nav-bar:hover, .nb-nav-bar[data-dragging="true"], .nb-nav-bar:focus-visible { background: linear-gradient(var(--nb-ring), var(--nb-ring)) center / 2px 100% no-repeat; }
.nb-nav-bar:focus-visible { outline: 2px solid var(--nb-ring); outline-offset: -2px; }
.nb-nav-bar[hidden] { display: none; }
.nb-navcollapse { display: inline-flex; }
@media (max-width: 860px) { .nb-nav-bar, .nb-navcollapse { display: none; } }
`;

// packages/ui/src/styles.ts
var cssText = styles_default;
var sheets = /* @__PURE__ */ new WeakMap();
var shared;
var THEME_SHEET = /* @__PURE__ */ Symbol.for("nebula.ui.themeSheet");
var themeSheet = () => globalThis[THEME_SHEET];
function adoptStyles(root) {
  if (sheets.has(root)) return () => {
  };
  const doc2 = root.ownerDocument ?? root;
  const win2 = doc2.defaultView;
  const Ctor = win2?.CSSStyleSheet ?? (typeof CSSStyleSheet !== "undefined" ? CSSStyleSheet : void 0);
  if (Ctor && "adoptedStyleSheets" in root && typeof Ctor.prototype.replaceSync === "function") {
    try {
      if (!shared || !(shared instanceof Ctor)) {
        shared = new Ctor();
        shared.replaceSync(cssText);
      }
      const sheet = shared;
      const t3 = themeSheet();
      const mine = t3 && t3 instanceof Ctor ? [sheet, t3] : [sheet];
      root.adoptedStyleSheets = [...root.adoptedStyleSheets, ...mine];
      sheets.set(root, sheet);
      return () => {
        root.adoptedStyleSheets = root.adoptedStyleSheets.filter((s3) => !mine.includes(s3));
        sheets.delete(root);
      };
    } catch {
    }
  }
  const el = doc2.createElement("style");
  el.setAttribute("data-nebula-ui", "");
  el.textContent = cssText;
  (root === doc2 ? doc2.head : root).prepend(el);
  sheets.set(root, el);
  return () => {
    el.remove();
    sheets.delete(root);
  };
}

// packages/ui/src/icons.ts
var ICONS = {
  home: "M3 10.5 12 3l9 7.5|M5 9.5V20a1 1 0 0 0 1 1h4v-6h4v6h4a1 1 0 0 0 1-1V9.5",
  puzzle: "M10 4a2 2 0 1 1 4 0v1h3a1 1 0 0 1 1 1v3h-1a2 2 0 1 0 0 4h1v3a1 1 0 0 1-1 1h-3v-1a2 2 0 1 0-4 0v1H7a1 1 0 0 1-1-1v-3H5a2 2 0 1 1 0-4h1V6a1 1 0 0 1 1-1h3z",
  shield: "M12 3 5 6v5.5c0 4.4 2.9 8.2 7 9.5 4.1-1.3 7-5.1 7-9.5V6z|m9 12 2 2 4-4",
  user: "M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8z|M4.5 20.5c.8-3.3 3.8-5 7.5-5s6.7 1.7 7.5 5",
  sun: "M12 16a4 4 0 1 0 0-8 4 4 0 0 0 0 8z|M12 2.5v2|M12 19.5v2|M4.9 4.9l1.4 1.4|M17.7 17.7l1.4 1.4|M2.5 12h2|M19.5 12h2|M4.9 19.1l1.4-1.4|M17.7 6.3l1.4-1.4",
  moon: "M20 14.5A8 8 0 0 1 9.5 4a8 8 0 1 0 10.5 10.5z",
  monitor: "M3 5h18v11H3z|M8 20h8|M12 16v4",
  search: "M11 18a7 7 0 1 0 0-14 7 7 0 0 0 0 14z|m20 20-4-4",
  command: "M9 9V6a3 3 0 1 0-3 3h3zm0 0h6m-6 0v6m6-6V6a3 3 0 1 1 3 3h-3zm0 0v6m0 0h3a3 3 0 1 1-3 3v-3zm0 0H9m0 0v3a3 3 0 1 1-3-3h3z",
  sparkles: "M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8z|M19 16l.7 2 2 .7-2 .7-.7 2-.7-2-2-.7 2-.7z",
  panel: "M4 5h16v14H4z|M15 5v14",
  menu: "M4 7h16|M4 12h16|M4 17h16",
  "panel-left": "M4 5h16v14H4z|M9 5v14",
  maximize: "M4 9V4h5|M20 9V4h-5|M4 15v5h5|M20 15v5h-5",
  minimize: "M9 4v5H4|M15 4v5h5|M9 20v-5H4|M15 20v-5h5",
  x: "M6 6l12 12|M18 6 6 18",
  "chevron-right": "m9 6 6 6-6 6",
  "chevron-down": "m6 9 6 6 6-6",
  "chevron-left": "m15 6-6 6 6 6",
  check: "m5 12.5 4.5 4.5L19 7.5",
  "check-circle": "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z|m8.5 12.3 2.5 2.5 4.5-5",
  "alert-triangle": "M12 4 2.8 19.5a1 1 0 0 0 .9 1.5h16.6a1 1 0 0 0 .9-1.5z|M12 10v4.5|M12 17.5v.01",
  "alert-circle": "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z|M12 7.5v5.5|M12 16.5v.01",
  info: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z|M12 11v5.5|M12 7.5v.01",
  "log-out": "M9 4H5a1 1 0 0 0-1 1v14a1 1 0 0 0 1 1h4|M16 8l4 4-4 4|M20 12H9",
  plus: "M12 5v14|M5 12h14",
  trash: "M4 7h16|M9 7V4h6v3|M6 7l1 13h10l1-13",
  refresh: "M20 11a8 8 0 0 0-14.5-3.5L4 9|M4 4v5h5|M4 13a8 8 0 0 0 14.5 3.5L20 15|M20 20v-5h-5",
  external: "M14 4h6v6|M20 4 10 14|M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5",
  inbox: "M3 13l3-8h12l3 8v6a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1z|M3 13h5l1 3h6l1-3h5",
  compass: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z|m15.5 8.5-2 5-5 2 2-5z",
  settings: "M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z|M19.4 13a7.6 7.6 0 0 0 0-2l2-1.6-2-3.4-2.4 1a7.5 7.5 0 0 0-1.7-1L15 3.5h-4L10.7 6a7.5 7.5 0 0 0-1.7 1l-2.4-1-2 3.4 2 1.6a7.6 7.6 0 0 0 0 2l-2 1.6 2 3.4 2.4-1a7.5 7.5 0 0 0 1.7 1l.3 2.5h4l.3-2.5a7.5 7.5 0 0 0 1.7-1l2.4 1 2-3.4z",
  key: "M8 15a4 4 0 1 1 3.9-4.9L21 11v3h-2v2h-3v-2h-2.2A4 4 0 0 1 8 15z|M7 11v.01",
  clock: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z|M12 7v5l3 2",
  list: "M9 6h11|M9 12h11|M9 18h11|M4.5 6v.01|M4.5 12v.01|M4.5 18v.01",
  grid: "M4 4h7v7H4z|M13 4h7v7h-7z|M4 13h7v7H4z|M13 13h7v7h-7z",
  store: "M4 9l1.5-5h13L20 9|M4 9a2.7 2.7 0 0 0 5.3 0 2.7 2.7 0 0 0 5.4 0A2.7 2.7 0 0 0 20 9|M5 11.5V20h14v-8.5|M10 20v-5h4v5",
  ban: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z|m5.6 5.6 12.8 12.8",
  lock: "M6 11h12v9H6z|M8.5 11V8a3.5 3.5 0 0 1 7 0v3",
  send: "M4 12 20 4l-5 16-3.5-6.5z|M11.5 13.5 20 4",
  stop: "M7 7h10v10H7z",
  copy: "M9 9h11v11H9z|M5 15V5a1 1 0 0 1 1-1h10",
  layers: "m12 3 9 5-9 5-9-5z|m3 13 9 5 9-5",
  bolt: "M13 3 5 13.5h6L10 21l8-10.5h-6z",
  more: "M5 12v.01|M12 12v.01|M19 12v.01",
  // one distinct glyph per kind of destination (nav, Home apps, palette): see docs/DESIGN.md "Iconography"
  database: "M12 10c4.4 0 8-1.3 8-3s-3.6-3-8-3-8 1.3-8 3 3.6 3 8 3z|M4 7v10c0 1.7 3.6 3 8 3s8-1.3 8-3V7|M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3",
  "chart-line": "M4 4v16h16|m7 15 4-5 3 3 5-7",
  "layout-grid": "M4 4h7v9H4z|M13 4h7v5h-7z|M13 11h7v9h-7z|M4 15h7v5H4z",
  "arrow-right-left": "M16 3l4 4-4 4|M20 7H9|M8 21l-4-4 4-4|M4 17h11",
  download: "M12 3v12|m7 11 5 5 5-5|M5 21h14",
  flask: "M9 3h6|M10 3v6.5L4.6 18.2A1.5 1.5 0 0 0 5.9 20.5h12.2a1.5 1.5 0 0 0 1.3-2.3L14 9.5V3|M7.5 14.5h9"
};

// ../../../node_modules/preact/jsx-runtime/dist/jsxRuntime.mjs
var f3 = 0;
function u3(e3, t3, n3, o4, i4, u5) {
  t3 || (t3 = {});
  var a3, c3, l3 = t3;
  "ref" in t3 && (a3 = t3.ref, delete t3.ref);
  var p3 = { type: e3, props: l3, key: n3, ref: a3, __k: null, __: null, __b: 0, __e: null, __d: void 0, __c: null, constructor: void 0, __v: --f3, __i: -1, __u: 0, __source: i4, __self: u5 };
  if ("function" == typeof e3 && (a3 = e3.defaultProps)) for (c3 in a3) void 0 === l3[c3] && (l3[c3] = a3[c3]);
  return l.vnode && l.vnode(p3), p3;
}

// packages/ui/src/components.tsx
var cx = (...c3) => c3.filter(Boolean).join(" ");
function Icon(p3) {
  const paths = (ICONS[p3.name] ?? ICONS.grid).split("|");
  const s3 = p3.size ?? 16;
  return /* @__PURE__ */ u3(
    "svg",
    {
      class: cx("nb-icon", p3.class),
      viewBox: "0 0 24 24",
      width: s3,
      height: s3,
      fill: "none",
      stroke: "currentColor",
      "stroke-width": "1.75",
      "stroke-linecap": "round",
      "stroke-linejoin": "round",
      "aria-hidden": p3.label ? void 0 : "true",
      role: p3.label ? "img" : void 0,
      "aria-label": p3.label,
      focusable: "false",
      children: paths.map((d3) => /* @__PURE__ */ u3("path", { d: d3 }, d3))
    }
  );
}
function Spinner(p3) {
  return /* @__PURE__ */ u3("span", { class: "nb-spinner", role: "status", "aria-label": p3.label ?? "Loading", style: p3.size ? { width: `${p3.size}px`, height: `${p3.size}px` } : void 0 });
}
function Skeleton(p3) {
  const n3 = p3.lines ?? 1;
  return /* @__PURE__ */ u3("div", { "aria-hidden": "true", class: p3.class, style: n3 > 1 ? "display:grid;gap:10px" : void 0, children: Array.from({ length: n3 }, (_3, i4) => /* @__PURE__ */ u3("span", { class: "nb-skeleton", style: { width: p3.width ?? (n3 > 1 && i4 === n3 - 1 ? "60%" : "100%"), height: p3.height } }, i4)) });
}
var ALERT_ICON = { info: "info", success: "check-circle", warning: "alert-triangle", danger: "alert-circle" };
function Alert(p3) {
  const tone = p3.tone ?? "info";
  return /* @__PURE__ */ u3("div", { class: cx("nb-alert", `nb-alert-${tone}`, p3.class), role: tone === "danger" || tone === "warning" ? "alert" : "status", children: [
    /* @__PURE__ */ u3(Icon, { name: ALERT_ICON[tone], size: 18 }),
    /* @__PURE__ */ u3("div", { class: "nb-alert-body", children: [
      p3.title && /* @__PURE__ */ u3("strong", { class: "nb-alert-title", children: p3.title }),
      p3.children
    ] }),
    p3.actions
  ] });
}
function Choice(p3) {
  const { label, description, kind, class: c3, id, ...rest } = p3;
  const uid = g2(), iid = id ?? uid;
  return /* @__PURE__ */ u3("label", { class: cx("nb-choice", rest.disabled && "nb-choice-off", c3), for: iid, children: [
    /* @__PURE__ */ u3("input", { id: iid, type: kind, class: kind === "radio" ? "nb-radio" : "nb-checkbox", "aria-describedby": description ? `${iid}-d` : void 0, ...rest }),
    /* @__PURE__ */ u3("span", { class: "nb-choice-text", children: [
      /* @__PURE__ */ u3("span", { class: "nb-choice-label", children: label }),
      description && /* @__PURE__ */ u3("span", { id: `${iid}-d`, class: "nb-choice-desc", children: description })
    ] })
  ] });
}
function Checkbox(p3) {
  return /* @__PURE__ */ u3(Choice, { ...p3, kind: "checkbox" });
}
function Radio(p3) {
  return /* @__PURE__ */ u3(Choice, { ...p3, kind: "radio" });
}
function Breadcrumbs(p3) {
  return /* @__PURE__ */ u3("nav", { class: "nb-crumbs", "aria-label": "Breadcrumb", children: /* @__PURE__ */ u3("ol", { children: p3.items.map((c3, i4) => {
    const last = i4 === p3.items.length - 1;
    return /* @__PURE__ */ u3("li", { children: [
      last ? /* @__PURE__ */ u3("span", { "aria-current": "page", children: c3.label }) : /* @__PURE__ */ u3("a", { href: c3.href ?? "#", onClick: c3.onClick && ((e3) => {
        e3.preventDefault();
        c3.onClick();
      }), children: c3.label }),
      !last && /* @__PURE__ */ u3(Icon, { name: "chevron-right", size: 14 })
    ] }, i4);
  }) }) });
}
function PageHeader(p3) {
  return /* @__PURE__ */ u3("header", { class: "nb-page-head", children: [
    /* @__PURE__ */ u3("div", { children: [
      p3.breadcrumbs && /* @__PURE__ */ u3(Breadcrumbs, { items: p3.breadcrumbs }),
      /* @__PURE__ */ u3("h1", { class: "nb-page-title", children: p3.title }),
      p3.description && /* @__PURE__ */ u3("p", { class: "nb-page-desc", children: p3.description })
    ] }),
    p3.actions && /* @__PURE__ */ u3("div", { class: "nb-page-actions", children: p3.actions })
  ] });
}
function EmptyState(p3) {
  return /* @__PURE__ */ u3("div", { class: cx("nb-empty", p3.tone === "danger" && "nb-empty-danger", p3.class), children: [
    /* @__PURE__ */ u3("span", { class: "nb-empty-icon", children: /* @__PURE__ */ u3(Icon, { name: p3.icon ?? "inbox", size: 22 }) }),
    /* @__PURE__ */ u3("h2", { class: "nb-empty-title", children: p3.title }),
    p3.description && /* @__PURE__ */ u3("p", { class: "nb-empty-desc", children: p3.description }),
    p3.actions && /* @__PURE__ */ u3("div", { class: "nb-empty-actions", children: p3.actions })
  ] });
}

// packages/ui/src/primitives.tsx
var cx2 = (...c3) => c3.filter(Boolean).join(" ");
function Root(p3) {
  const [docTheme, setDocTheme] = h2(readDocTheme);
  y2(() => {
    if (p3.theme || typeof MutationObserver === "undefined" || typeof document === "undefined") return;
    const mo = new MutationObserver(() => setDocTheme(readDocTheme()));
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
    setDocTheme(readDocTheme());
    return () => mo.disconnect();
  }, [p3.theme]);
  return /* @__PURE__ */ u3("div", { class: cx2("nb-root", p3.class), "data-theme": p3.theme ?? docTheme, "data-density": p3.density, children: p3.children });
}
function readDocTheme() {
  const t3 = typeof document === "undefined" ? void 0 : document.documentElement?.dataset?.theme;
  return t3 === "dark" || t3 === "light" ? t3 : void 0;
}
function Button({ variant = "primary", size = "md", class: c3, type: type2 = "button", onClick, loading, block, children, ...rest }) {
  return /* @__PURE__ */ u3(
    "button",
    {
      type: type2,
      class: cx2("nb-btn", variant !== "primary" && `nb-btn-${variant}`, size !== "md" && `nb-btn-${size}`, block && "nb-btn-block", c3),
      onClick: onClick && ((e3) => {
        if (!rest.disabled && !loading) onClick(e3);
      }),
      "aria-busy": loading ? "true" : void 0,
      ...rest,
      disabled: rest.disabled || loading,
      children: [
        loading && /* @__PURE__ */ u3(Spinner, {}),
        children
      ]
    }
  );
}
function Input({ label, hint, error, id, class: c3, ...rest }) {
  const uid = g2();
  const iid = id ?? uid;
  return /* @__PURE__ */ u3("div", { class: "nb-field", children: [
    label && /* @__PURE__ */ u3("label", { class: "nb-label", for: iid, children: label }),
    /* @__PURE__ */ u3(
      "input",
      {
        id: iid,
        class: cx2("nb-input", c3),
        "aria-invalid": error ? "true" : void 0,
        "aria-describedby": error || hint ? `${iid}-d` : void 0,
        ...rest
      }
    ),
    (error || hint) && /* @__PURE__ */ u3("span", { id: `${iid}-d`, class: error ? "nb-error" : "nb-hint", children: error ?? hint })
  ] });
}
function Select({ label, hint, error, id, options, class: c3, ...rest }) {
  const uid = g2();
  const iid = id ?? uid;
  return /* @__PURE__ */ u3("div", { class: "nb-field", children: [
    label && /* @__PURE__ */ u3("label", { class: "nb-label", for: iid, children: label }),
    /* @__PURE__ */ u3(
      "select",
      {
        id: iid,
        class: cx2("nb-select", c3),
        "aria-invalid": error ? "true" : void 0,
        "aria-describedby": error || hint ? `${iid}-d` : void 0,
        ...rest,
        children: options.map((o4) => /* @__PURE__ */ u3("option", { value: o4.value, disabled: o4.disabled, children: o4.label }, o4.value))
      }
    ),
    (error || hint) && /* @__PURE__ */ u3("span", { id: `${iid}-d`, class: error ? "nb-error" : "nb-hint", children: error ?? hint })
  ] });
}
var FOCUSABLE = 'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';
function Dialog(p3) {
  const ref = A2(null);
  const tid = g2();
  y2(() => {
    if (!p3.open) return;
    const el = ref.current;
    const prev = el.getRootNode().activeElement;
    (el.querySelector(FOCUSABLE) ?? el).focus();
    return () => prev?.focus?.();
  }, [p3.open]);
  if (!p3.open) return null;
  const onKey = (e3) => {
    if (e3.key === "Escape") {
      e3.stopPropagation();
      p3.onClose();
      return;
    }
    if (e3.key !== "Tab") return;
    const f4 = Array.from(ref.current.querySelectorAll(FOCUSABLE));
    if (!f4.length) {
      e3.preventDefault();
      return;
    }
    const active = ref.current.getRootNode().activeElement;
    if (e3.shiftKey && (active === f4[0] || active === ref.current)) {
      e3.preventDefault();
      f4[f4.length - 1].focus();
    } else if (!e3.shiftKey && active === f4[f4.length - 1]) {
      e3.preventDefault();
      f4[0].focus();
    }
  };
  return /* @__PURE__ */ u3("div", { class: "nb-overlay", "data-testid": "overlay", onMouseDown: (e3) => {
    if (e3.target === e3.currentTarget) p3.onClose();
  }, children: /* @__PURE__ */ u3("div", { ref, class: "nb-dialog", role: "dialog", "aria-modal": "true", "aria-labelledby": tid, tabIndex: -1, onKeyDown: onKey, children: [
    /* @__PURE__ */ u3("h2", { id: tid, class: "nb-dialog-title", children: p3.title }),
    p3.description && /* @__PURE__ */ u3("p", { class: "nb-dialog-desc", children: p3.description }),
    p3.children,
    p3.actions && /* @__PURE__ */ u3("div", { class: "nb-dialog-actions", children: p3.actions })
  ] }) });
}
var ToastCtx = G(null);

// packages/ui/src/data/data.css
var data_default = `/* @nebula/ui/data: styles of the shared data-page pieces (toolbar, range picker, chart panel, workbench, error state, chips).
   Loaded only with the data entry. Kit tokens only; both themes and 390 px are covered by the same rules. */
@layer nb-base {
/* toolbar: one row of groups, wraps between groups, actions stay right */
.nbd-toolbar { display: flex; align-items: center; gap: 8px 16px; flex-wrap: wrap; padding: 8px 10px; background: var(--nb-card); border: 1px solid var(--nb-border); border-radius: var(--nb-radius-lg); }
.nbd-toolbar-main { display: flex; align-items: center; gap: 8px 12px; flex-wrap: wrap; flex: 1 1 auto; min-width: 0; }
.nbd-toolbar-actions { display: flex; align-items: center; gap: 10px; flex: none; margin-left: auto; }
.nbd-toolbar-sub { flex: 0 0 100%; display: flex; flex-wrap: wrap; align-items: center; gap: 8px 16px; padding-top: 8px; border-top: 1px solid var(--nb-border); }
.nbd-group { display: flex; align-items: center; gap: 6px; min-width: 0; }
.nbd-grow { flex: 1 1 14rem; }
.nbd-inline > .nbd-glabel { display: inline; }
.nbd-gbody { display: flex; align-items: center; gap: 6px; min-width: 0; flex: 1; }
.nbd-glabel { display: none; font-size: var(--nb-text-2xs); text-transform: uppercase; letter-spacing: .06em; font-weight: 600; color: var(--nb-muted-fg); }
.nbd-toolbar .nb-field { min-width: 0; }
.nbd-toolbar .nb-select, .nbd-toolbar .nb-input { height: var(--nb-control-h-sm); font-size: var(--nb-text-sm); width: auto; min-width: 9rem; max-width: 100%; }
.nbd-toolbar .nb-btn { height: var(--nb-control-h-sm); }
.nbd-toolbar .nb-btn-block { width: 100%; }
/* segmented control */
.nbd-seg { display: inline-flex; padding: 2px; gap: 2px; background: var(--nb-muted); border: 1px solid var(--nb-border); border-radius: var(--nb-radius); }
.nbd-seg-btn { font: inherit; font-size: var(--nb-text-sm); font-weight: 550; line-height: 1; height: calc(var(--nb-control-h) - 8px); min-width: 2.4em; padding: 0 10px; border: 0; border-radius: calc(var(--nb-radius) - 2px); background: transparent; color: var(--nb-muted-fg); cursor: pointer;
  transition: background var(--nb-dur-1) var(--nb-ease), color var(--nb-dur-1) var(--nb-ease); }
.nbd-seg-sm .nbd-seg-btn { height: calc(var(--nb-control-h-sm) - 6px); padding: 0 9px; font-size: var(--nb-text-xs); }
.nbd-seg-btn:hover { color: var(--nb-fg); }
.nbd-seg-btn[aria-pressed="true"] { background: var(--nb-card); color: var(--nb-fg); box-shadow: 0 0 0 1px var(--nb-border-strong); }
.nbd-seg-btn:focus-visible, .nbd-custom:focus-visible, .nbd-chip:focus-visible, .nbd-legend button:focus-visible, .nbd-link:focus-visible { outline: 2px solid var(--nb-ring); outline-offset: 1px; }
/* range picker */
.nbd-range { position: relative; display: inline-flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.nbd-custom { display: inline-flex; align-items: center; gap: 6px; font: inherit; font-size: var(--nb-text-xs); font-weight: 550; height: var(--nb-control-h-sm); padding: 0 10px; border-radius: var(--nb-radius); border: 1px solid var(--nb-input); background: var(--nb-card); color: var(--nb-fg); cursor: pointer; max-width: 100%; }
.nbd-custom span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.nbd-custom:hover { background: var(--nb-hover); }
.nbd-custom[aria-pressed="true"] { background: var(--nb-accent); color: var(--nb-accent-fg); border-color: var(--nb-accent-fg); }
.nbd-pop { position: absolute; z-index: 20; top: calc(100% + 6px); right: 0; width: 20rem; max-width: calc(100vw - 32px); display: flex; flex-direction: column; gap: 10px; padding: 14px; background: var(--nb-card); border: 1px solid var(--nb-border-strong); border-radius: var(--nb-radius-xl); box-shadow: var(--nb-shadow-2); animation: nbd-pop var(--nb-dur-2) var(--nb-ease); }
.nbd-pop .nb-input { height: var(--nb-control-h); font-size: var(--nb-text-sm); font-family: var(--nb-mono); }
.nbd-pop p { margin: 0; }
.nbd-pop-actions { display: flex; justify-content: flex-end; gap: 8px; }
@keyframes nbd-pop { from { transform: translateY(-4px) scale(.98); } to { transform: none; } }
/* chart panel */
.nbd-panel { background: var(--nb-card); border: 1px solid var(--nb-border); border-radius: var(--nb-radius-lg); color: var(--nb-fg); min-width: 0; }
.nbd-panel-head { display: flex; align-items: center; gap: 4px 14px; flex-wrap: wrap; padding: 10px 14px 0; }
.nbd-panel-title { margin: 0; font-size: var(--nb-text-sm); font-weight: 600; display: flex; align-items: baseline; gap: 8px; }
.nbd-panel-sub { font-weight: 400; color: var(--nb-muted-fg); font-size: var(--nb-text-xs); }
.nbd-panel-actions { margin-left: auto; display: flex; gap: 6px; align-items: center; }
.nbd-panel-body { padding: 8px 14px 10px; min-width: 0; transition: opacity var(--nb-dur-2) var(--nb-ease); }
.nbd-panel[data-busy="true"] .nbd-panel-body { opacity: .6; }
.nbd-panel-foot { padding: 6px 14px 10px; color: var(--nb-muted-fg); font-size: var(--nb-text-xs); border-top: 1px solid var(--nb-border); }
.nbd-skel { padding: 4px 0; }
.nbd-legend { list-style: none; margin: 0; padding: 0; display: flex; flex-wrap: wrap; gap: 2px 10px; font-size: var(--nb-text-xs); color: var(--nb-muted-fg); }
.nbd-legend li > *, .nbd-legend button { display: inline-flex; align-items: center; gap: 6px; font: inherit; color: inherit; background: none; border: 0; padding: 1px 4px; border-radius: var(--nb-radius-sm); }
.nbd-legend button { cursor: pointer; }
.nbd-legend button:hover { background: var(--nb-hover); color: var(--nb-fg); }
.nbd-legend button[aria-pressed="false"] { text-decoration: line-through; opacity: .6; }
.nbd-legend i { width: 10px; height: 10px; border-radius: 2px; display: inline-block; flex: none; }
/* workbench: resizable sidebar beside results */
.nbd-bench { min-width: 0; container-type: inline-size; }
.nbd-bench .nb-split { height: auto; min-height: 320px; }
.nbd-bench .nb-split-sized { padding-right: 14px; }
.nbd-bench .nb-split-rest { padding-left: 14px; overflow: visible; }
.nbd-bench .nb-split-pane { overflow: visible; }
.nbd-bench-side { display: flex; flex-direction: column; gap: 20px; min-width: 0; }
.nbd-bench-main { display: flex; flex-direction: column; gap: 14px; min-width: 0; }
/* the kit's own stacking rule cannot see its container (a container query never matches the container itself), so the workbench is the container */
@container (max-width: 640px) { .nbd-bench .nb-split-v { flex-direction: column-reverse; } .nbd-bench .nb-split-v > .nb-split-bar { width: auto; height: 1px; margin: calc(var(--nb-splitter-w) / 2 - .5px) 0; cursor: row-resize; } .nbd-bench .nb-split-v > .nb-split-sized { width: auto !important; flex: none !important; max-height: none; padding-right: 0; padding-top: 14px; } .nbd-bench .nb-split-rest { padding-left: 0; padding-bottom: 0; flex: none !important; height: auto; min-height: 0; } .nbd-bench .nb-split-bar { display: none; } }
.nbd-side { min-width: 0; }
.nbd-side-head { display: flex; align-items: center; gap: 8px; margin-bottom: 8px; }
.nbd-side-title { margin: 0; flex: 1; font-size: var(--nb-text-2xs); text-transform: uppercase; letter-spacing: .07em; font-weight: 600; color: var(--nb-muted-fg); display: flex; align-items: center; gap: 8px; }
.nbd-side-toggle { font: inherit; letter-spacing: inherit; text-transform: inherit; font-weight: inherit; color: inherit; background: none; border: 0; padding: 2px 4px 2px 0; margin: 0; display: inline-flex; align-items: center; gap: 6px; cursor: pointer; border-radius: var(--nb-radius-sm); }
.nbd-side-toggle:hover { color: var(--nb-fg); }
.nbd-side-toggle:focus-visible { outline: 2px solid var(--nb-ring); outline-offset: 2px; }
.nbd-count { font-weight: 550; color: var(--nb-muted-fg); background: var(--nb-muted); border-radius: var(--nb-radius-full); padding: 1px 7px; letter-spacing: 0; }
/* error state */
.nbd-error .nb-empty { padding: 28px 20px; }
.nbd-error-compact .nb-empty { padding: 16px 16px; }
.nbd-error-hint { display: block; max-width: 60ch; }
.nbd-error-detail { display: block; margin: 4px auto 0; text-align: left; padding: 10px 12px; font: var(--nb-text-xs)/1.5 var(--nb-mono); white-space: pre-wrap; word-break: break-word; background: var(--nb-muted); border: 1px solid var(--nb-border); border-radius: var(--nb-radius); color: var(--nb-fg); max-height: 180px; overflow: auto; max-width: 70ch; }
/* row menu and status dot */
.nbd-menu-wrap { display: inline-flex; }
.nbd-menu-btn { display: inline-flex; align-items: center; justify-content: center; width: var(--nb-control-h-sm); height: var(--nb-control-h-sm); padding: 0; border: 1px solid transparent; border-radius: var(--nb-radius); background: transparent; color: var(--nb-muted-fg); cursor: pointer;
  transition: background var(--nb-dur-1) var(--nb-ease), color var(--nb-dur-1) var(--nb-ease); }
.nbd-menu-btn:hover, .nbd-menu-btn[aria-expanded="true"] { background: var(--nb-hover); color: var(--nb-fg); }
.nbd-menu-btn:focus-visible { outline: 2px solid var(--nb-ring); outline-offset: 1px; }
.nbd-menu { position: fixed; right: auto; min-width: 188px; transform-origin: top left; }
.nbd-menu-danger { color: var(--nb-danger); }
.nbd-menu-danger:hover, .nbd-menu-danger:focus-visible { background: var(--nb-danger-bg); }
.nbd-menu .nb-menu-item:focus-visible { outline: none; background: var(--nb-hover); }
.nbd-sdot { display: inline-flex; align-items: center; gap: 7px; font-size: var(--nb-text-sm); color: var(--nb-fg); min-width: 0; }
.nbd-sdot > i { width: 7px; height: 7px; border-radius: 50%; flex: none; background: var(--nb-muted-fg); opacity: .6; }
.nbd-sdot[data-tone="success"] > i { background: var(--nb-success); opacity: 1; }
.nbd-sdot[data-tone="danger"] > i { background: var(--nb-danger); opacity: 1; }
.nbd-sdot[data-tone="warning"] > i { background: var(--nb-warning); opacity: 1; }
/* chips and shortcuts */
.nbd-chips { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
.nbd-chips-lead { font-size: var(--nb-text-xs); color: var(--nb-muted-fg); margin-right: 2px; }
.nbd-chip { font: inherit; font-size: var(--nb-text-xs); line-height: 1; height: 24px; padding: 0 10px; border-radius: var(--nb-radius-full); background: var(--nb-card); color: var(--nb-fg); border: 1px solid var(--nb-border-strong); cursor: pointer; max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  transition: background var(--nb-dur-1) var(--nb-ease), border-color var(--nb-dur-1) var(--nb-ease); }
.nbd-chip:hover { background: var(--nb-accent); border-color: var(--nb-accent-fg); color: var(--nb-accent-fg); }
.nbd-chip-mono { font-family: var(--nb-mono); }
.nbd-keys { display: inline-flex; gap: 3px; align-items: center; }
@media (hover: none) { .nbd-keys { display: none; } }
.nbd-filters-btn { display: none; align-items: center; gap: 6px; font: inherit; font-size: var(--nb-text-sm); font-weight: 550; height: var(--nb-control-h-sm); padding: 0 10px; border-radius: var(--nb-radius); border: 1px solid var(--nb-input); background: var(--nb-card); color: var(--nb-fg); cursor: pointer; white-space: nowrap; }
.nbd-filters-btn:hover { background: var(--nb-hover); }
.nbd-filters-btn[aria-expanded="true"] { background: var(--nb-accent); color: var(--nb-accent-fg); border-color: var(--nb-accent-fg); }
.nbd-filters-btn:focus-visible { outline: 2px solid var(--nb-ring); outline-offset: 1px; }
.nbd-filters-sum { color: var(--nb-muted-fg); font-weight: 450; max-width: 6.5rem; overflow: hidden; text-overflow: ellipsis; }
.nbd-filters-btn[aria-expanded="true"] .nbd-filters-sum { color: inherit; }
@media (max-width: 640px) {
  .nbd-toolbar-main, .nbd-group { flex-direction: column; align-items: stretch; width: 100%; }
  .nbd-group, .nbd-grow { flex: none; }
  .nbd-glabel, .nbd-inline > .nbd-glabel { display: block; }
  .nbd-gbody { flex-wrap: wrap; }
  .nbd-toolbar-actions { width: 100%; margin-left: 0; }
  .nbd-toolbar .nb-select, .nbd-toolbar .nb-input { width: 100%; }
  .nbd-range { display: flex; }
  .nbd-pop { left: 0; right: auto; }
  .nbd-keys { display: none; }
  /* a collapsible toolbar is one row: the primary group, the Filters button, the actions. The rest is a panel under that row. */
  .nbd-toolbar[data-collapsible="true"] { flex-wrap: wrap; gap: 8px; }
  .nbd-toolbar[data-collapsible="true"] .nbd-toolbar-main { display: contents; }
  .nbd-toolbar[data-collapsible="true"] .nbd-group[data-primary="true"] { flex: 1 1 0; width: auto; order: 1; min-width: 0; }
  .nbd-toolbar[data-collapsible="true"] .nbd-group[data-primary="true"] .nb-select { min-width: 0; }
  .nbd-toolbar[data-collapsible="true"] .nbd-group[data-primary="true"] > .nbd-glabel { display: none; }
  .nbd-toolbar[data-collapsible="true"] .nbd-filters-btn { display: inline-flex; order: 2; flex: none; }
  .nbd-toolbar[data-collapsible="true"] .nbd-toolbar-actions { order: 3; width: auto; margin-left: 0; flex: none; gap: 6px; }
  .nbd-toolbar[data-collapsible="true"] .nbd-group:not([data-primary="true"]), .nbd-toolbar[data-collapsible="true"] .nbd-toolbar-sub { display: none; order: 4; }
  .nbd-toolbar[data-collapsible="true"][data-open="true"] .nbd-group:not([data-primary="true"]) { display: flex; flex: 0 0 100%; width: 100%; padding-top: 8px; border-top: 1px solid var(--nb-border); }
  .nbd-toolbar[data-collapsible="true"][data-open="true"] .nbd-toolbar-sub { display: flex; order: 5; }
  .nbd-toolbar[data-collapsible="true"] .nbd-toolbar-sub { flex-direction: column; align-items: stretch; }
}
}
`;

// packages/ui/src/data/styles.ts
var dataCssText = data_default;
var done = /* @__PURE__ */ new WeakSet();
var shared2;
function adoptDataStyles(node) {
  const root = node?.getRootNode?.();
  if (!root || done.has(root)) return;
  done.add(root);
  const doc2 = root.ownerDocument ?? root;
  const Ctor = doc2.defaultView?.CSSStyleSheet ?? (typeof CSSStyleSheet !== "undefined" ? CSSStyleSheet : void 0);
  if (Ctor && "adoptedStyleSheets" in root && typeof Ctor.prototype.replaceSync === "function") {
    try {
      if (!shared2 || !(shared2 instanceof Ctor)) {
        shared2 = new Ctor();
        shared2.replaceSync(dataCssText);
      }
      root.adoptedStyleSheets = [...root.adoptedStyleSheets, shared2];
      return;
    } catch {
    }
  }
  const el = doc2.createElement("style");
  el.setAttribute("data-nebula-data", "");
  el.textContent = dataCssText;
  (root === doc2 ? doc2.head : root).prepend(el);
}
function useDataStyles() {
  const ref = A2(null);
  _2(() => {
    adoptDataStyles(ref.current);
  }, []);
  return ref;
}

// packages/ui/src/data/layout.tsx
function ErrorState(p3) {
  const ref = useDataStyles();
  return /* @__PURE__ */ u3("div", { ref, class: cx2("nbd-error", p3.compact && "nbd-error-compact"), role: "alert", children: /* @__PURE__ */ u3(
    EmptyState,
    {
      tone: "danger",
      icon: "alert-circle",
      title: p3.title,
      description: /* @__PURE__ */ u3(b, { children: [
        p3.message && /* @__PURE__ */ u3("span", { class: "nbd-error-detail", "data-testid": p3.testId, children: p3.message }),
        p3.hint && /* @__PURE__ */ u3("span", { class: "nbd-error-hint", children: p3.hint })
      ] }),
      actions: /* @__PURE__ */ u3(b, { children: [
        p3.onRetry && /* @__PURE__ */ u3(Button, { size: "sm", variant: "outline", loading: p3.retrying, "data-testid": "retry", onClick: p3.onRetry, children: [
          /* @__PURE__ */ u3(Icon, { name: "refresh", size: 14 }),
          "Try again"
        ] }),
        p3.actions
      ] })
    }
  ) });
}

// packages/ui/src/data/menu.tsx
function RowMenu(p3) {
  const ref = useDataStyles();
  const uid = g2();
  const btn = A2(null), list = A2(null);
  const [at, setAt] = h2(null);
  const open = at !== null;
  const close = (refocus = true) => {
    setAt(null);
    if (refocus) btn.current?.focus();
  };
  const show = () => {
    const r4 = btn.current.getBoundingClientRect();
    const w3 = 188;
    const vw = typeof window !== "undefined" && window.innerWidth > 0 ? window.innerWidth : r4.right + w3;
    setAt({ top: r4.bottom + 6, left: Math.max(8, Math.min(r4.right - w3, vw - w3 - 8)) });
  };
  const items = () => Array.from(list.current?.querySelectorAll('[role="menuitem"]:not(:disabled)') ?? []);
  y2(() => {
    if (open) items()[0]?.focus();
  }, [open]);
  y2(() => {
    if (!open) return;
    const away = (e3) => {
      if (ref.current && !e3.composedPath().includes(ref.current)) setAt(null);
    };
    const gone = () => setAt(null);
    const moved = () => {
      const r4 = btn.current?.getBoundingClientRect();
      if (!r4 || Math.abs(r4.bottom + 6 - at.top) > 2) setAt(null);
    };
    document.addEventListener("pointerdown", away, true);
    window.addEventListener("resize", gone);
    window.addEventListener("scroll", moved, true);
    return () => {
      document.removeEventListener("pointerdown", away, true);
      window.removeEventListener("resize", gone);
      window.removeEventListener("scroll", moved, true);
    };
  }, [open]);
  const onKey = (e3) => {
    const els = items(), i4 = els.indexOf(e3.target);
    if (e3.key === "Escape") {
      e3.preventDefault();
      e3.stopPropagation();
      close();
    } else if (e3.key === "Tab") close(false);
    else if (e3.key === "ArrowDown") {
      e3.preventDefault();
      els[(i4 + 1) % els.length]?.focus();
    } else if (e3.key === "ArrowUp") {
      e3.preventDefault();
      els[(i4 - 1 + els.length) % els.length]?.focus();
    } else if (e3.key === "Home") {
      e3.preventDefault();
      els[0]?.focus();
    } else if (e3.key === "End") {
      e3.preventDefault();
      els.at(-1)?.focus();
    }
  };
  return /* @__PURE__ */ u3("span", { ref, class: cx2("nbd-menu-wrap", p3.class), children: [
    /* @__PURE__ */ u3(
      "button",
      {
        ref: btn,
        type: "button",
        class: "nbd-menu-btn",
        "aria-label": p3.label,
        "aria-haspopup": "menu",
        "aria-expanded": open,
        "aria-controls": open ? uid : void 0,
        "data-testid": p3.testId,
        onClick: () => open ? close(false) : show(),
        onKeyDown: (e3) => {
          if (e3.key === "ArrowDown" && !open) {
            e3.preventDefault();
            show();
          }
        },
        children: /* @__PURE__ */ u3(Icon, { name: "more", size: 16 })
      }
    ),
    open && /* @__PURE__ */ u3("div", { ref: list, id: uid, class: "nb-menu nbd-menu", role: "menu", "aria-label": p3.label, style: { top: `${at.top}px`, left: `${at.left}px` }, onKeyDown: onKey, children: p3.items.map((it, i4) => it === "separator" ? /* @__PURE__ */ u3("div", { class: "nb-menu-sep", role: "separator" }, "s" + i4) : /* @__PURE__ */ u3(
      "button",
      {
        type: "button",
        role: "menuitem",
        class: cx2("nb-menu-item", it.danger && "nbd-menu-danger"),
        disabled: it.disabled,
        "data-testid": it.testId,
        onClick: () => {
          close(false);
          it.onSelect();
        },
        children: [
          it.icon && /* @__PURE__ */ u3(Icon, { name: it.icon, size: 14 }),
          it.label
        ]
      },
      it.id
    )) })
  ] });
}
function StatusDot(p3) {
  const ref = useDataStyles();
  return /* @__PURE__ */ u3("span", { ref, class: cx2("nbd-sdot", p3.class), "data-tone": p3.tone ?? "neutral", "data-testid": p3.testId, children: [
    /* @__PURE__ */ u3("i", { "aria-hidden": "true" }),
    p3.children
  ] });
}

// extensions/migrate/web/src/store.ts
var side = () => ({ type: "", mode: "datasource", datasourceId: "", config: {}, creds: {} });
var blankForm = () => ({ name: "", scope: { data: true, queries: false, dashboards: false }, source: side(), sink: side(), range: "24h", from: "", to: "", names: "", window: "1h" });
var initial = (isAdmin) => ({
  loading: true,
  setupError: "",
  isAdmin,
  types: null,
  datasources: [],
  jobs: [],
  view: "list",
  step: 1,
  job: null,
  form: blankForm(),
  busy: "",
  error: "",
  hint: "",
  notice: "",
  confirm: "",
  tool: "",
  tq: { from: "spl", to: "ppl", text: "", result: null },
  di: { importer: "", fileName: "", content: "", result: null, bindings: {} }
});
var BUSY = ["running", "pausing", "cancelling"];
var RANGE_PRESETS = { "24h": ["-24h", "now"], "7d": ["-168h", "now"], "30d": ["-720h", "now"], all: ["", ""] };
function createStore(ctx, opts = {}) {
  let s3 = initial(ctx.user.roles.includes("admin"));
  const subs = /* @__PURE__ */ new Set();
  const set = (p3) => {
    s3 = { ...s3, ...p3 };
    for (const f4 of [...subs]) {
      try {
        f4();
      } catch (e3) {
        ctx.log.warn("migrate subscriber failed", { error: String(e3?.message ?? e3) });
      }
    }
  };
  let timer, gone = false;
  const call = async (method, path, body) => {
    const r4 = await ctx.api.fetch(path, { method, headers: body === void 0 ? {} : { "Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID() }, body: body === void 0 ? void 0 : JSON.stringify(body) });
    let j3;
    if (r4.status !== 204) {
      try {
        j3 = await r4.json();
      } catch {
      }
    }
    if (!r4.ok) throw Object.assign(new Error(String(j3?.message ?? `request failed (${r4.status})`)), { code: String(j3?.code ?? "http_" + r4.status), hint: j3?.hint });
    return j3;
  };
  const fail = (e3) => {
    const x3 = e3;
    set({ busy: "", error: x3.message, hint: x3.hint ?? "" });
  };
  const form = (p3) => set({ form: { ...s3.form, ...p3 }, error: "", hint: "" });
  const sideOf = (w3) => s3.form[w3];
  const patchSide = (w3, p3) => form({ [w3]: { ...s3.form[w3], ...p3 } });
  const desc = (w3, type2 = sideOf(w3).type) => (w3 === "source" ? s3.types?.sources : s3.types?.sinks)?.find((d3) => d3.id === type2);
  const dsFor = (type2) => s3.datasources.filter((d3) => d3.type === type2);
  const lastDsType = (w3) => sideOf(w3).type;
  const poll = () => {
    clearTimeout(timer);
    const j3 = s3.job;
    if (gone || !j3 || !(BUSY.includes(j3.state) || j3.verify?.state === "running")) return;
    timer = setTimeout(() => void api.reload().then(poll, poll), opts.pollMs ?? 1e3);
  };
  const adopt = (j3) => {
    set({ job: j3, jobs: s3.jobs.some((x3) => x3.id === j3.id) ? s3.jobs.map((x3) => x3.id === j3.id ? j3 : x3) : [j3, ...s3.jobs] });
    poll();
    return j3;
  };
  const endpointBody = (w3) => {
    const e3 = s3.form[w3];
    if (e3.mode === "datasource" && e3.datasourceId) return { datasourceId: e3.datasourceId };
    const config = {};
    for (const [k3, v3] of Object.entries(e3.config)) if (v3.trim()) config[k3] = v3.trim();
    const credentials = Object.fromEntries(Object.entries(e3.creds).filter(([, v3]) => v3));
    return { type: e3.type, config, ...Object.keys(credentials).length ? { credentials } : {} };
  };
  const validate = () => {
    const f4 = s3.form;
    if (!f4.name.trim()) return "Give the migration a name.";
    if (!f4.scope.data && !f4.scope.queries && !f4.scope.dashboards) return "Choose what to move: data, queries or dashboards.";
    if (f4.scope.data) {
      for (const [w3, label] of [["source", "source"], ["sink", "target"]]) {
        const e3 = f4[w3];
        if (!e3.type) return `Choose the ${label} type.`;
        if (e3.mode === "datasource" && !e3.datasourceId) return `Choose a data source for the ${label}, or enter a new connection.`;
        if (e3.mode === "new") {
          for (const r4 of desc(w3, e3.type)?.configSchema?.required ?? []) if (!(e3.config[r4] ?? "").trim()) return `The ${label} needs "${r4}".`;
        }
      }
      if (f4.range === "custom" && (!f4.from.trim() || !f4.to.trim())) return "Enter both ends of the time range.";
    }
    return "";
  };
  const jobBody = () => {
    const f4 = s3.form;
    const [from, to] = f4.range === "custom" ? [f4.from.trim(), f4.to.trim()] : RANGE_PRESETS[f4.range];
    const names = f4.names.split(",").map((x3) => x3.trim()).filter(Boolean);
    return {
      name: f4.name.trim(),
      scope: f4.scope,
      ...f4.scope.data ? { source: endpointBody("source"), sink: endpointBody("sink"), selection: { ...from ? { from } : {}, ...to ? { to } : {}, ...names.length ? { names } : {} }, run: { window: f4.window || "1h" } } : {}
    };
  };
  const api = {
    get: () => s3,
    subscribe(f4) {
      subs.add(f4);
      return () => void subs.delete(f4);
    },
    go: (path) => ctx.ui.navigate(path),
    desc,
    dsFor,
    dispose() {
      gone = true;
      clearTimeout(timer);
      subs.clear();
    },
    async init() {
      set({ loading: true, setupError: "" });
      if (!s3.isAdmin) {
        set({ loading: false });
        return;
      }
      try {
        const [types2, list, jobs] = await Promise.all([call("GET", "/v1/migrate/types"), ctx.data.listDatasources(), call("GET", "/v1/migrate/jobs")]);
        set({ types: types2, datasources: list, jobs: jobs.items, loading: false, setupError: "", di: { ...s3.di, importer: s3.di.importer || types2.importers[0]?.id || "" } });
        const q3 = new URLSearchParams(typeof location === "undefined" ? "" : location.search);
        if (q3.get("tool") === "dashboards") {
          api.openTool("dashboards");
          if (q3.get("importer")) api.di({ importer: q3.get("importer") });
        }
      } catch (e3) {
        set({ loading: false, setupError: e3.message });
      }
    },
    async refreshList() {
      try {
        set({ jobs: (await call("GET", "/v1/migrate/jobs")).items });
      } catch (e3) {
        fail(e3);
      }
    },
    async reload() {
      if (!s3.job) return;
      try {
        adopt(await call("GET", `/v1/migrate/jobs/${s3.job.id}`));
      } catch (e3) {
        fail(e3);
      }
    },
    // ---- navigation
    newMigration() {
      set({ view: "wizard", step: 1, job: null, form: blankForm(), error: "", hint: "", notice: "", confirm: "", tool: "" });
    },
    openJob(id) {
      const j3 = s3.jobs.find((x3) => x3.id === id || x3.name === id);
      if (!j3) throw new Error(`unknown migration ${id}`);
      const st = j3.state === "draft" ? 3 : j3.state === "completed" || j3.state === "cancelled" ? 5 : 4;
      set({ view: "wizard", job: j3, step: st, error: "", hint: "", notice: "", confirm: "", tool: "", form: { ...blankForm(), name: j3.name, scope: j3.spec.scope } });
      poll();
    },
    backToList() {
      clearTimeout(timer);
      set({ view: "list", job: null, confirm: "", tool: "", error: "", hint: "", notice: "" });
      void api.refreshList();
    },
    setStep(n3) {
      set({ step: n3, error: "", hint: "" });
    },
    openTool(t3) {
      set({ view: "wizard", job: s3.view === "wizard" ? s3.job : null, tool: t3, error: "", hint: "", notice: "" });
    },
    closeTool() {
      set({ tool: "", view: s3.job ? "wizard" : "list" });
    },
    // ---- form
    setName(v3) {
      form({ name: v3 });
    },
    setScope(k3, v3) {
      form({ scope: { ...s3.form.scope, [k3]: v3 } });
    },
    setType(w3, type2) {
      const dss = dsFor(type2);
      form({ [w3]: { ...side(), type: type2, mode: dss.length ? "datasource" : "new", datasourceId: dss.length === 1 ? dss[0].id : "" } });
    },
    setMode(w3, mode) {
      patchSide(w3, { mode, creds: {} });
    },
    setDatasource(w3, id) {
      patchSide(w3, { datasourceId: id });
    },
    setConfig(w3, k3, v3) {
      patchSide(w3, { config: { ...s3.form[w3].config, [k3]: v3 } });
    },
    setCred(w3, k3, v3) {
      patchSide(w3, { creds: { ...s3.form[w3].creds, [k3]: v3 } });
    },
    setRange(range) {
      form({ range });
    },
    setTimes(from, to) {
      form({ from, to, range: "custom" });
    },
    setNames(v3) {
      form({ names: v3 });
    },
    setWindow(v3) {
      form({ window: v3 });
    },
    lastDsType,
    // ---- jobs
    async create() {
      const bad = validate();
      if (bad) {
        set({ error: bad, hint: "" });
        throw new Error(bad);
      }
      set({ busy: "create", error: "", hint: "" });
      try {
        const j3 = await call("POST", "/v1/migrate/jobs", jobBody());
        set({ busy: "", form: { ...s3.form, source: { ...s3.form.source, creds: {} }, sink: { ...s3.form.sink, creds: {} } }, step: 3 });
        adopt(j3);
        return j3;
      } catch (e3) {
        fail(e3);
        throw e3;
      }
    },
    async plan() {
      if (!s3.job) throw new Error("create the migration first");
      set({ busy: "plan", error: "", hint: "", notice: "" });
      try {
        const j3 = await call("POST", `/v1/migrate/jobs/${s3.job.id}/plan`, {});
        set({ busy: "", notice: "Plan ready. Nothing was written." });
        return adopt(j3);
      } catch (e3) {
        fail(e3);
        throw e3;
      }
    },
    askConfirm(c3) {
      set({ confirm: c3 });
    },
    async run(restart = false) {
      if (!s3.job) throw new Error("create the migration first");
      set({ busy: "run", error: "", hint: "", notice: "", confirm: "" });
      try {
        const j3 = await call("POST", `/v1/migrate/jobs/${s3.job.id}/run`, { confirm: true, ...restart ? { restart: true } : {} });
        set({ busy: "", step: 4 });
        return adopt(j3);
      } catch (e3) {
        fail(e3);
        throw e3;
      }
    },
    async pause() {
      return act("pause", "pause");
    },
    async cancel() {
      set({ confirm: "" });
      return act("cancel", "cancel");
    },
    async verify(sample = 20) {
      if (!s3.job) throw new Error("create the migration first");
      set({ busy: "verify", error: "", hint: "" });
      try {
        const j3 = await call("POST", `/v1/migrate/jobs/${s3.job.id}/verify`, { sample });
        set({ busy: "", step: 5 });
        return adopt(j3);
      } catch (e3) {
        fail(e3);
        throw e3;
      }
    },
    async remove() {
      if (!s3.job) return;
      set({ busy: "delete", error: "", confirm: "" });
      try {
        await call("DELETE", `/v1/migrate/jobs/${s3.job.id}`);
        set({ busy: "", job: null, view: "list", jobs: s3.jobs.filter((x3) => x3.id !== s3.job.id), notice: "Migration deleted." });
      } catch (e3) {
        fail(e3);
        throw e3;
      }
    },
    async report() {
      if (!s3.job) throw new Error("create the migration first");
      return call("GET", `/v1/migrate/jobs/${s3.job.id}/report`);
    },
    async downloadReport() {
      const r4 = await api.report();
      const url = URL.createObjectURL(new Blob([JSON.stringify(r4, null, 2)], { type: "application/json" }));
      const a3 = document.createElement("a");
      a3.href = url;
      a3.download = `migration-${s3.job.id}-report.json`;
      a3.click();
      setTimeout(() => URL.revokeObjectURL(url), 1e3);
      set({ notice: "Report downloaded." });
      return { filename: a3.download };
    },
    // ---- queries and dashboards
    tq(p3) {
      set({ tq: { ...s3.tq, ...p3, result: p3.result === void 0 && (p3.text !== void 0 || p3.from || p3.to) ? null : p3.result ?? s3.tq.result } });
    },
    async translate() {
      if (!s3.tq.text.trim()) {
        set({ error: "Enter a query to convert." });
        throw new Error("empty query");
      }
      set({ busy: "translate", error: "", hint: "" });
      try {
        const result = await call("POST", "/v1/migrate/queries/translate", { from: s3.tq.from, to: s3.tq.to, text: s3.tq.text, ...s3.job?.spec.scope.queries ? { jobId: s3.job.id } : {} });
        set({ busy: "", tq: { ...s3.tq, result } });
        if (s3.job?.spec.scope.queries) await api.reload();
        return result;
      } catch (e3) {
        fail(e3);
        throw e3;
      }
    },
    di(p3) {
      set({ di: { ...s3.di, ...p3, result: p3.importer || p3.content !== void 0 ? null : s3.di.result } });
    },
    async importDashboards(save) {
      if (!s3.di.content.trim()) {
        set({ error: "Choose a file or paste the export first." });
        throw new Error("no content");
      }
      set({ busy: save ? "save" : "import", error: "", hint: "" });
      try {
        const result = await call("POST", "/v1/migrate/dashboards/import", {
          importer: s3.di.importer,
          content: s3.di.content,
          save,
          ...save ? { bindings: s3.di.bindings } : {},
          ...s3.job?.spec.scope.dashboards ? { jobId: s3.job.id } : {}
        });
        set({ busy: "", di: { ...s3.di, result }, notice: save ? `Imported ${result.dashboards.length} dashboard${result.dashboards.length === 1 ? "" : "s"}.` : "" });
        if (s3.job?.spec.scope.dashboards) await api.reload();
        return result;
      } catch (e3) {
        fail(e3);
        throw e3;
      }
    },
    bind(name, id) {
      set({ di: { ...s3.di, bindings: { ...s3.di.bindings, [name]: id } } });
    },
    /** What the agent and the commands see: names, counts and states. Never credentials, never the pasted export. */
    summary() {
      const j3 = s3.job;
      return {
        route: "/migrate",
        admin: s3.isAdmin,
        loading: s3.loading,
        view: s3.view,
        step: s3.view === "wizard" ? s3.step : void 0,
        error: s3.error || void 0,
        notice: s3.notice || void 0,
        busy: s3.busy || void 0,
        migrations: s3.jobs.map((x3) => ({ id: x3.id, name: x3.name, state: x3.state, source: x3.spec.source.type ?? x3.spec.source.datasourceName, sink: x3.spec.sink.type ?? x3.spec.sink.datasourceName })),
        current: j3 ? {
          id: j3.id,
          name: j3.name,
          state: j3.state,
          scope: j3.spec.scope,
          plan: j3.plan ? { streams: j3.plan.streams.length, tasks: j3.plan.tasks, estimatedRecords: j3.plan.estimatedRecords, warnings: j3.plan.warnings ?? [] } : null,
          progress: j3.progress ?? null,
          verify: j3.verify ? { state: j3.verify.state, ok: j3.verify.report?.ok, error: j3.verify.error } : null,
          error: j3.error || void 0
        } : null,
        form: { name: s3.form.name, scope: s3.form.scope, sourceType: s3.form.source.type, sinkType: s3.form.sink.type, range: s3.form.range },
        sourceTypes: s3.types?.sources.map((d3) => d3.id) ?? [],
        sinkTypes: s3.types?.sinks.map((d3) => d3.id) ?? [],
        importers: s3.types?.importers.map((d3) => d3.id) ?? [],
        datasources: s3.datasources.map((d3) => ({ id: d3.id, name: d3.name, type: d3.type }))
      };
    }
  };
  async function act(op, busy) {
    if (!s3.job) throw new Error("no migration is open");
    set({ busy, error: "", hint: "" });
    try {
      const j3 = await call("POST", `/v1/migrate/jobs/${s3.job.id}/${op}`, {});
      set({ busy: "" });
      return adopt(j3);
    } catch (e3) {
      fail(e3);
      throw e3;
    }
  }
  return api;
}

// extensions/migrate/web/src/app.tsx
function useStore(x3) {
  const [, bump] = h2(0);
  y2(() => {
    const off = x3.subscribe(() => bump((n3) => n3 + 1));
    bump((n3) => n3 + 1);
    return off;
  }, [x3]);
  return x3.get();
}
var stateTone = (s3) => s3 === "completed" ? "success" : s3 === "failed" ? "danger" : s3 === "running" || s3 === "pausing" || s3 === "cancelling" ? "warning" : "neutral";
var stateText = (s3) => ({ draft: "Not planned", planned: "Planned", running: "Running", pausing: "Pausing", paused: "Paused", cancelling: "Cancelling", cancelled: "Cancelled", completed: "Completed", failed: "Failed" })[s3] ?? s3;
var when = (t3) => t3 ? new Date(t3).toLocaleString() : "";
var num = (n3) => n3.toLocaleString();
var SIGNALS = (d3) => d3 ? d3.signals.join(", ") : "";
function Step(p3) {
  return /* @__PURE__ */ u3("section", { class: "mg-step", "data-state": p3.state, "aria-labelledby": `mg-s${p3.n}`, "data-testid": p3.testId, children: [
    /* @__PURE__ */ u3("header", { class: "mg-step-head", children: [
      /* @__PURE__ */ u3("span", { class: "mg-num", "aria-hidden": "true", children: p3.state === "done" ? /* @__PURE__ */ u3(Icon, { name: "check", size: 14 }) : p3.n }),
      /* @__PURE__ */ u3("div", { children: [
        /* @__PURE__ */ u3("h2", { id: `mg-s${p3.n}`, class: "mg-h2", children: p3.title }),
        /* @__PURE__ */ u3("p", { class: "mg-hint", children: p3.hint })
      ] })
    ] }),
    /* @__PURE__ */ u3("div", { class: "mg-step-body", children: p3.children })
  ] });
}
function Problem({ st }) {
  return /* @__PURE__ */ u3("div", { "aria-live": "polite", class: "mg-live", children: [
    st.error && /* @__PURE__ */ u3(Alert, { tone: "danger", title: "Problem", children: [
      /* @__PURE__ */ u3("span", { "data-testid": "error", children: st.error }),
      st.hint && /* @__PURE__ */ u3("p", { class: "nb-hint", children: st.hint })
    ] }),
    st.notice && /* @__PURE__ */ u3(Alert, { tone: "success", children: /* @__PURE__ */ u3("span", { "data-testid": "notice", children: st.notice }) })
  ] });
}
function ReportList({ items, testId }) {
  const rows = (items ?? []).filter((i4) => i4.status !== "exact");
  if (!rows.length) return /* @__PURE__ */ u3("p", { class: "mg-hint", "data-testid": testId, children: "Everything was converted without loss." });
  return /* @__PURE__ */ u3("ul", { class: "mg-report", "data-testid": testId, children: rows.map((i4, n3) => /* @__PURE__ */ u3("li", { children: [
    /* @__PURE__ */ u3(StatusDot, { tone: i4.status === "unsupported" ? "danger" : "warning", children: i4.status }),
    " ",
    /* @__PURE__ */ u3("span", { children: [
      i4.path ? /* @__PURE__ */ u3("strong", { children: [
        i4.path,
        ": "
      ] }) : null,
      i4.message
    ] })
  ] }, n3)) });
}
function Connection({ x: x3, st, w: w3 }) {
  const e3 = st.form[w3];
  const label = w3 === "source" ? "source" : "target";
  const types2 = (w3 === "source" ? st.types?.sources : st.types?.sinks) ?? [];
  const d3 = x3.desc(w3);
  const dss = e3.type ? x3.dsFor(e3.type) : [];
  const props = Object.entries(d3?.configSchema?.properties ?? {});
  const creds = Object.keys(d3?.credentialSchema?.properties ?? {});
  return /* @__PURE__ */ u3("div", { class: "mg-conn", "data-testid": `conn-${w3}`, children: [
    /* @__PURE__ */ u3("fieldset", { class: "mg-fs", children: [
      /* @__PURE__ */ u3("legend", { class: "mg-legend", children: w3 === "source" ? "Where does the data come from?" : "Where should it go?" }),
      /* @__PURE__ */ u3("div", { class: "mg-types", children: types2.map((t3) => /* @__PURE__ */ u3(Radio, { name: `mg-type-${w3}`, label: t3.label, description: `${SIGNALS(t3)}${t3.owner && t3.owner !== "builtin" ? ` \xB7 from ${t3.owner}` : ""}`, "data-testid": `${w3}-type-${t3.id}`, checked: e3.type === t3.id, onChange: () => x3.setType(w3, t3.id) }, t3.id)) })
    ] }),
    e3.type && /* @__PURE__ */ u3(b, { children: [
      /* @__PURE__ */ u3("fieldset", { class: "mg-fs", children: [
        /* @__PURE__ */ u3("legend", { class: "mg-legend", children: "Connection" }),
        /* @__PURE__ */ u3("div", { class: "mg-types", children: [
          /* @__PURE__ */ u3(Radio, { name: `mg-mode-${w3}`, label: "Use a data source", description: dss.length ? "Reuses the address and credential already saved in this workspace." : `No ${d3?.label ?? e3.type} data source yet.`, disabled: !dss.length, "data-testid": `${w3}-mode-datasource`, checked: e3.mode === "datasource", onChange: () => x3.setMode(w3, "datasource") }),
          /* @__PURE__ */ u3(Radio, { name: `mg-mode-${w3}`, label: "New connection", description: "Enter the address here; credentials go to the encrypted vault and are never shown again.", "data-testid": `${w3}-mode-new`, checked: e3.mode === "new", onChange: () => x3.setMode(w3, "new") })
        ] })
      ] }),
      e3.mode === "datasource" ? /* @__PURE__ */ u3(
        Select,
        {
          label: `${w3 === "source" ? "Source" : "Target"} data source`,
          "data-testid": `${w3}-ds`,
          value: e3.datasourceId,
          onChange: (ev) => x3.setDatasource(w3, ev.currentTarget.value),
          options: [{ value: "", label: "Choose a data source" }, ...dss.map((o4) => ({ value: o4.id, label: o4.name }))]
        }
      ) : /* @__PURE__ */ u3("div", { class: "mg-grid", children: [
        props.map(([k3, p3]) => /* @__PURE__ */ u3(Input, { label: k3, "data-testid": `${w3}-cfg-${k3}`, value: e3.config[k3] ?? "", placeholder: p3.default !== void 0 ? String(p3.default) : void 0, hint: p3.description, required: d3?.configSchema?.required?.includes(k3), onInput: (ev) => x3.setConfig(w3, k3, ev.currentTarget.value) }, k3)),
        creds.map((k3) => /* @__PURE__ */ u3(Input, { type: "password", label: `Credential: ${k3}`, "data-testid": `${w3}-cred-${k3}`, autocomplete: "new-password", value: e3.creds[k3] ?? "", hint: "Optional. Stored encrypted; the page cannot read it back.", onInput: (ev) => x3.setCred(w3, k3, ev.currentTarget.value) }, k3))
      ] }),
      /* @__PURE__ */ u3("p", { class: "mg-note", children: [
        "The ",
        label,
        " is reached through the operator's network policy: private and metadata addresses are refused unless the operator allows them."
      ] })
    ] })
  ] });
}
function endpointText(e3) {
  return e3.datasourceName ?? (e3.datasourceId ? `data source ${e3.datasourceId}` : e3.type ?? "");
}
function QueryTool({ x: x3, st }) {
  const t3 = st.types;
  const pairs = t3?.translators ?? [];
  const froms = [...new Set(pairs.map((p3) => p3.from))], tos = [...new Set(pairs.filter((p3) => p3.from === st.tq.from).map((p3) => p3.to))];
  return /* @__PURE__ */ u3("section", { class: "mg-tool", "data-testid": "tool-queries", "aria-label": "Convert queries", children: [
    /* @__PURE__ */ u3("div", { class: "mg-grid", children: [
      /* @__PURE__ */ u3(Select, { label: "From", "data-testid": "tq-from", value: st.tq.from, onChange: (e3) => x3.tq({ from: e3.currentTarget.value, to: pairs.find((p3) => p3.from === e3.currentTarget.value)?.to ?? "" }), options: froms.map((f4) => ({ value: f4, label: f4.toUpperCase() })) }),
      /* @__PURE__ */ u3(Select, { label: "To", "data-testid": "tq-to", value: st.tq.to, onChange: (e3) => x3.tq({ to: e3.currentTarget.value }), options: tos.map((f4) => ({ value: f4, label: f4.toUpperCase() })) })
    ] }),
    /* @__PURE__ */ u3("div", { class: "nb-field", children: [
      /* @__PURE__ */ u3("label", { class: "nb-label", for: "mg-q", children: "Query" }),
      /* @__PURE__ */ u3("textarea", { id: "mg-q", class: "mg-text", rows: 4, "data-testid": "tq-text", value: st.tq.text, spellcheck: false, onInput: (e3) => x3.tq({ text: e3.currentTarget.value }), placeholder: "index=web status>=500 | stats count by host" })
    ] }),
    /* @__PURE__ */ u3("div", { children: /* @__PURE__ */ u3(Button, { "data-testid": "tq-run", loading: st.busy === "translate", onClick: () => void x3.translate().catch(() => void 0), children: "Convert query" }) }),
    st.tq.result && /* @__PURE__ */ u3("div", { "data-testid": "tq-result", class: "mg-out", children: [
      /* @__PURE__ */ u3("div", { class: "mg-row", children: [
        /* @__PURE__ */ u3("strong", { children: "Result" }),
        /* @__PURE__ */ u3(StatusDot, { tone: st.tq.result.status === "exact" ? "success" : st.tq.result.status === "approximate" ? "warning" : "danger", children: st.tq.result.status })
      ] }),
      st.tq.result.text ? /* @__PURE__ */ u3("pre", { class: "mg-pre", "data-testid": "tq-text-out", children: st.tq.result.text }) : /* @__PURE__ */ u3("p", { class: "mg-hint", children: "This query cannot be converted." }),
      /* @__PURE__ */ u3(ReportList, { items: st.tq.result.report.items, testId: "tq-report" })
    ] })
  ] });
}
function DashboardTool({ x: x3, st }) {
  const imps = st.types?.importers ?? [];
  const cur = imps.find((i4) => i4.id === st.di.importer);
  const r4 = st.di.result;
  const onFile = (ev) => {
    const f4 = ev.currentTarget.files?.[0];
    if (!f4) return;
    void f4.text().then((content) => x3.di({ content, fileName: f4.name }));
  };
  const placeholders = r4?.dashboards.flatMap((d3) => d3.placeholders ?? []) ?? [];
  const names = [.../* @__PURE__ */ new Set([...r4?.unbound ?? [], ...placeholders.map((p3) => p3.name)])];
  const allBound = names.every((n3) => st.di.bindings[n3]);
  const saved = r4?.dashboards.filter((d3) => d3.saved) ?? [];
  return /* @__PURE__ */ u3("section", { class: "mg-tool", "data-testid": "tool-dashboards", "aria-label": "Import dashboards", children: [
    /* @__PURE__ */ u3("div", { class: "mg-grid", children: [
      /* @__PURE__ */ u3(Select, { label: "Export format", "data-testid": "di-importer", value: st.di.importer, onChange: (e3) => x3.di({ importer: e3.currentTarget.value }), options: imps.map((i4) => ({ value: i4.id, label: i4.label ?? i4.id })) }),
      /* @__PURE__ */ u3("div", { class: "nb-field", children: [
        /* @__PURE__ */ u3("label", { class: "nb-label", for: "mg-file", children: "Export file" }),
        /* @__PURE__ */ u3("input", { id: "mg-file", type: "file", class: "mg-file", "data-testid": "di-file", onChange: onFile }),
        /* @__PURE__ */ u3("span", { class: "nb-hint", children: st.di.fileName || `Or paste the ${cur?.label ?? "export"} below.` })
      ] })
    ] }),
    /* @__PURE__ */ u3("div", { class: "nb-field", children: [
      /* @__PURE__ */ u3("label", { class: "nb-label", for: "mg-c", children: "Export content" }),
      /* @__PURE__ */ u3("textarea", { id: "mg-c", class: "mg-text", rows: 5, "data-testid": "di-content", spellcheck: false, value: st.di.content, onInput: (e3) => x3.di({ content: e3.currentTarget.value, fileName: "" }) })
    ] }),
    /* @__PURE__ */ u3("div", { children: /* @__PURE__ */ u3(Button, { variant: "outline", "data-testid": "di-preview", loading: st.busy === "import", onClick: () => void x3.importDashboards(false).catch(() => void 0), children: "Preview conversion" }) }),
    r4 && /* @__PURE__ */ u3("div", { class: "mg-out", "data-testid": "di-result", children: [
      /* @__PURE__ */ u3("div", { class: "mg-row", children: [
        /* @__PURE__ */ u3("strong", { children: [
          r4.dashboards.length,
          " ",
          r4.dashboards.length === 1 ? "dashboard" : "dashboards"
        ] }),
        /* @__PURE__ */ u3(StatusDot, { tone: r4.status === "exact" ? "success" : r4.status === "approximate" ? "warning" : "danger", children: r4.status })
      ] }),
      /* @__PURE__ */ u3("ul", { class: "mg-list", children: r4.dashboards.map((d3) => /* @__PURE__ */ u3("li", { "data-testid": `di-dash-${d3.id}`, children: [
        /* @__PURE__ */ u3("strong", { children: d3.name }),
        " ",
        /* @__PURE__ */ u3("span", { class: "nb-hint", children: [
          d3.panels,
          " panels",
          d3.skipped?.length ? `, ${d3.skipped.length} skipped` : ""
        ] }),
        d3.saved && d3.open && /* @__PURE__ */ u3(Button, { size: "sm", variant: "outline", "data-testid": `di-open-${d3.id}`, onClick: () => x3.go(d3.open), children: "Open in Dashboards" })
      ] }, d3.id)) }),
      /* @__PURE__ */ u3(ReportList, { items: r4.report.items, testId: "di-report" }),
      !saved.length && names.length > 0 && /* @__PURE__ */ u3("fieldset", { class: "mg-fs", children: [
        /* @__PURE__ */ u3("legend", { class: "mg-legend", children: "Which data source replaces each name in the export?" }),
        /* @__PURE__ */ u3("div", { class: "mg-grid", children: names.map((n3) => /* @__PURE__ */ u3(
          Select,
          {
            label: n3,
            "data-testid": `di-bind-${n3}`,
            value: st.di.bindings[n3] ?? "",
            onChange: (e3) => x3.bind(n3, e3.currentTarget.value),
            options: [{ value: "", label: "Choose a data source" }, ...st.datasources.map((d3) => ({ value: d3.id, label: `${d3.name} (${d3.type})` }))]
          },
          n3
        )) })
      ] }),
      !saved.length && r4.dashboards.length > 0 && /* @__PURE__ */ u3("div", { children: [
        /* @__PURE__ */ u3(Button, { "data-testid": "di-save", loading: st.busy === "save", disabled: !allBound, onClick: () => void x3.importDashboards(true).catch(() => void 0), children: "Import into Dashboards" }),
        !allBound && /* @__PURE__ */ u3("span", { class: "nb-hint", children: " Choose a data source for every name first." })
      ] })
    ] })
  ] });
}
function Tools({ x: x3, st }) {
  return /* @__PURE__ */ u3(b, { children: [
    /* @__PURE__ */ u3(Problem, { st }),
    st.tool === "queries" && /* @__PURE__ */ u3(QueryTool, { x: x3, st }),
    st.tool === "dashboards" && /* @__PURE__ */ u3(DashboardTool, { x: x3, st })
  ] });
}
function List({ x: x3, st }) {
  const actions = /* @__PURE__ */ u3(b, { children: [
    /* @__PURE__ */ u3(Button, { variant: "outline", "data-testid": "open-queries", onClick: () => x3.openTool("queries"), children: "Convert a query" }),
    /* @__PURE__ */ u3(Button, { variant: "outline", "data-testid": "open-dashboards", onClick: () => x3.openTool("dashboards"), children: "Import dashboards" }),
    /* @__PURE__ */ u3(Button, { "data-testid": "new-migration", onClick: () => x3.newMigration(), children: [
      /* @__PURE__ */ u3(Icon, { name: "plus", size: 14 }),
      "New migration"
    ] })
  ] });
  return /* @__PURE__ */ u3("div", { class: "mg-page", "data-testid": "migrate", children: [
    /* @__PURE__ */ u3(PageHeader, { title: "Migration", description: "Move logs, traces and metrics from another system into OpenTelemetry storage, and convert queries and dashboards. Every step can be previewed first.", actions }),
    /* @__PURE__ */ u3(Problem, { st }),
    st.jobs.length === 0 ? /* @__PURE__ */ u3(
      EmptyState,
      {
        icon: "arrow-right-left",
        title: "No migrations yet",
        description: "Start with a source you already run: Splunk, ClickHouse, Prometheus or OpenSearch. You pick what to move, preview the plan, and nothing is written until you confirm.",
        actions: /* @__PURE__ */ u3(b, { children: [
          /* @__PURE__ */ u3(Button, { "data-testid": "empty-new", onClick: () => x3.newMigration(), children: "New migration" }),
          /* @__PURE__ */ u3(Button, { variant: "outline", onClick: () => x3.openTool("dashboards"), children: "Import dashboards only" })
        ] })
      }
    ) : /* @__PURE__ */ u3("ul", { class: "mg-jobs", "data-testid": "jobs", children: st.jobs.map((j3) => /* @__PURE__ */ u3("li", { class: "mg-job", "data-testid": `job-${j3.id}`, "data-state": j3.state, children: [
      /* @__PURE__ */ u3("button", { type: "button", class: "mg-job-main", onClick: () => x3.openJob(j3.id), "aria-label": `Open ${j3.name}`, children: [
        /* @__PURE__ */ u3("span", { class: "mg-job-name", children: j3.name }),
        /* @__PURE__ */ u3("span", { class: "mg-hint", children: j3.spec.scope.data ? `${endpointText(j3.spec.source)} to ${endpointText(j3.spec.sink)}` : [j3.spec.scope.queries && "queries", j3.spec.scope.dashboards && "dashboards"].filter(Boolean).join(" and ") })
      ] }),
      /* @__PURE__ */ u3(StatusDot, { tone: stateTone(j3.state), children: stateText(j3.state) }),
      /* @__PURE__ */ u3("span", { class: "nb-hint mg-when", children: when(j3.updatedAt) }),
      /* @__PURE__ */ u3(RowMenu, { label: `Actions for ${j3.name}`, testId: `menu-${j3.id}`, items: [{ id: "open", label: "Open", onSelect: () => x3.openJob(j3.id) }] })
    ] }, j3.id)) })
  ] });
}
function PlanStep({ x: x3, st, j: j3 }) {
  const p3 = j3.plan;
  return /* @__PURE__ */ u3(b, { children: [
    !p3 ? /* @__PURE__ */ u3("p", { class: "mg-hint", children: "The plan connects to the source, lists what would move and how long it takes, and checks the target. It writes nothing and creates nothing." }) : /* @__PURE__ */ u3("div", { "data-testid": "plan", children: [
      /* @__PURE__ */ u3("p", { class: "mg-hint", "data-testid": "plan-summary", children: [
        p3.streams.length,
        " ",
        p3.streams.length === 1 ? "stream" : "streams",
        ", ",
        num(p3.estimatedRecords),
        " estimated records, ",
        p3.tasks,
        " ",
        p3.tasks === 1 ? "task" : "tasks",
        "."
      ] }),
      (p3.warnings ?? []).map((w3) => /* @__PURE__ */ u3(Alert, { tone: "warning", children: w3 }, w3)),
      /* @__PURE__ */ u3("div", { class: "mg-tablewrap", children: /* @__PURE__ */ u3("table", { class: "nb-table", children: [
        /* @__PURE__ */ u3("caption", { class: "nb-sr", children: "Streams to migrate" }),
        /* @__PURE__ */ u3("thead", { children: /* @__PURE__ */ u3("tr", { children: [
          /* @__PURE__ */ u3("th", { scope: "col", children: "Stream" }),
          /* @__PURE__ */ u3("th", { scope: "col", children: "Signal" }),
          /* @__PURE__ */ u3("th", { scope: "col", class: "mg-r", children: "Estimated" }),
          /* @__PURE__ */ u3("th", { scope: "col", class: "mg-r", children: "Windows" })
        ] }) }),
        /* @__PURE__ */ u3("tbody", { children: p3.streams.map((s3) => /* @__PURE__ */ u3("tr", { "data-testid": `plan-${s3.stream.name}`, children: [
          /* @__PURE__ */ u3("td", { children: /* @__PURE__ */ u3("code", { children: s3.stream.name }) }),
          /* @__PURE__ */ u3("td", { children: s3.stream.signal }),
          /* @__PURE__ */ u3("td", { class: "mg-r nb-num", children: num(s3.stream.est) }),
          /* @__PURE__ */ u3("td", { class: "mg-r nb-num", children: s3.windows })
        ] }, s3.stream.name)) })
      ] }) })
    ] }),
    /* @__PURE__ */ u3("div", { children: /* @__PURE__ */ u3(Button, { variant: p3 ? "outline" : "primary", "data-testid": "plan-run", loading: st.busy === "plan", disabled: BUSY.includes(j3.state), onClick: () => void x3.plan().catch(() => void 0), children: p3 ? "Plan again" : "Plan (dry run)" }) })
  ] });
}
function RunStep({ x: x3, st, j: j3 }) {
  const pr = j3.progress;
  const total = pr?.tasks ?? j3.plan?.tasks ?? 0, done2 = (pr?.done ?? 0) + (pr?.skipped ?? 0);
  const pct = total ? Math.min(100, Math.round(done2 / total * 100)) : 0;
  const busy = BUSY.includes(j3.state);
  const recs = Object.entries(pr?.records ?? {}).filter(([, v3]) => v3 > 0);
  return /* @__PURE__ */ u3(b, { children: [
    /* @__PURE__ */ u3("div", { class: "mg-row", children: [
      /* @__PURE__ */ u3(StatusDot, { tone: stateTone(j3.state), children: /* @__PURE__ */ u3("span", { "data-testid": "job-state", children: stateText(j3.state) }) }),
      j3.state === "paused" && /* @__PURE__ */ u3("span", { class: "mg-hint", children: "Progress is saved. Resume continues where it stopped." })
    ] }),
    (pr || busy) && /* @__PURE__ */ u3("div", { class: "mg-progress", "data-testid": "progress", children: [
      /* @__PURE__ */ u3("div", { class: "mg-bar", role: "progressbar", "aria-label": `Migrating ${j3.name}`, "aria-valuemin": 0, "aria-valuemax": Math.max(total, 1), "aria-valuenow": done2, children: /* @__PURE__ */ u3("i", { style: { width: `${total ? pct : 8}%` }, "data-indeterminate": total ? void 0 : "true" }) }),
      /* @__PURE__ */ u3("span", { class: "mg-hint", "data-testid": "progress-text", children: [
        done2,
        " of ",
        total,
        " tasks",
        pr?.failed ? `, ${pr.failed} failed` : "",
        recs.length ? `. Records: ${recs.map(([k3, v3]) => `${k3} ${num(v3)}`).join(", ")}` : ""
      ] })
    ] }),
    j3.error && /* @__PURE__ */ u3(Alert, { tone: "danger", title: j3.state === "failed" ? "The run failed" : "Note", children: /* @__PURE__ */ u3("span", { "data-testid": "job-error", children: j3.error }) }),
    (j3.result?.errors ?? []).slice(0, 5).map((e3, i4) => /* @__PURE__ */ u3(Alert, { tone: "danger", children: /* @__PURE__ */ u3("code", { children: e3 }) }, i4)),
    /* @__PURE__ */ u3("div", { class: "mg-row", children: [
      !busy && j3.state !== "completed" && j3.state !== "cancelled" && /* @__PURE__ */ u3(Button, { "data-testid": "run", loading: st.busy === "run", disabled: !j3.plan, onClick: () => x3.askConfirm("run"), children: j3.state === "paused" || j3.state === "failed" ? "Resume" : "Start migration" }),
      j3.state === "running" && /* @__PURE__ */ u3(Button, { variant: "outline", "data-testid": "pause", loading: st.busy === "pause", onClick: () => void x3.pause().catch(() => void 0), children: "Pause" }),
      (busy || j3.state === "paused" || j3.state === "failed") && /* @__PURE__ */ u3(Button, { variant: "ghost", class: "nb-btn-quiet-danger", "data-testid": "cancel", disabled: j3.state === "cancelling", onClick: () => x3.askConfirm("cancel"), children: "Cancel migration" }),
      j3.state === "completed" && /* @__PURE__ */ u3(Button, { variant: "outline", "data-testid": "run-again", onClick: () => x3.askConfirm("run"), children: "Run again" })
    ] }),
    !j3.plan && /* @__PURE__ */ u3("p", { class: "mg-hint", children: "Plan the migration first; running needs the plan." })
  ] });
}
function VerifyStep({ x: x3, st, j: j3 }) {
  const v3 = j3.verify;
  const rep = v3?.report;
  return /* @__PURE__ */ u3(b, { children: [
    /* @__PURE__ */ u3("p", { class: "mg-hint", children: "Verification reads both sides (it writes nothing): it compares record counts for the migrated range and re-reads a sample of records from the source to diff them field by field against the target." }),
    /* @__PURE__ */ u3("div", { class: "mg-row", children: [
      /* @__PURE__ */ u3(Button, { variant: "outline", "data-testid": "verify", loading: st.busy === "verify" || v3?.state === "running", disabled: BUSY.includes(j3.state) || !j3.spec.scope.data, onClick: () => void x3.verify().catch(() => void 0), children: v3 ? "Verify again" : "Verify" }),
      /* @__PURE__ */ u3(Button, { "data-testid": "download-report", onClick: () => void x3.downloadReport().catch(() => void 0), children: [
        /* @__PURE__ */ u3(Icon, { name: "download", size: 14 }),
        "Download report (JSON)"
      ] })
    ] }),
    v3?.state === "failed" && /* @__PURE__ */ u3(Alert, { tone: "danger", title: "Verification could not run", children: /* @__PURE__ */ u3("span", { "data-testid": "verify-error", children: v3.error }) }),
    rep && /* @__PURE__ */ u3("div", { "data-testid": "verify-result", "data-ok": rep.ok, children: [
      /* @__PURE__ */ u3(Alert, { tone: rep.ok ? "success" : "danger", title: rep.ok ? "Source and target match" : "Source and target differ", children: rep.ok ? "Counts are equal and the sampled records are identical." : "See the differences below. Running the migration again repairs missing records." }),
      /* @__PURE__ */ u3("div", { class: "mg-tablewrap", children: /* @__PURE__ */ u3("table", { class: "nb-table", children: [
        /* @__PURE__ */ u3("caption", { class: "nb-sr", children: "Record counts" }),
        /* @__PURE__ */ u3("thead", { children: /* @__PURE__ */ u3("tr", { children: [
          /* @__PURE__ */ u3("th", { scope: "col", children: "Signal" }),
          /* @__PURE__ */ u3("th", { scope: "col", class: "mg-r", children: "Source" }),
          /* @__PURE__ */ u3("th", { scope: "col", class: "mg-r", children: "Target" }),
          /* @__PURE__ */ u3("th", { scope: "col", children: "Result" })
        ] }) }),
        /* @__PURE__ */ u3("tbody", { children: rep.counts.map((c3, i4) => /* @__PURE__ */ u3("tr", { "data-testid": `count-${c3.signal}`, children: [
          /* @__PURE__ */ u3("td", { children: [
            c3.signal,
            c3.name ? ` ${c3.name}` : ""
          ] }),
          /* @__PURE__ */ u3("td", { class: "mg-r nb-num", children: num(c3.source) }),
          /* @__PURE__ */ u3("td", { class: "mg-r nb-num", children: num(c3.sink) }),
          /* @__PURE__ */ u3("td", { children: /* @__PURE__ */ u3(StatusDot, { tone: c3.ok ? "success" : "danger", children: c3.ok ? "equal" : "differs" }) })
        ] }, i4)) })
      ] }) }),
      rep.samples.map((s3) => /* @__PURE__ */ u3("p", { class: "mg-hint", "data-testid": `sample-${s3.stream}`, children: [
        /* @__PURE__ */ u3("code", { children: s3.stream }),
        ": ",
        s3.checked,
        " sampled, ",
        s3.missing,
        " missing, ",
        s3.nDiffs,
        " with differences",
        s3.skipped ? ` (${s3.skipped})` : ""
      ] }, s3.stream))
    ] }),
    (j3.artifacts.queries.length > 0 || j3.artifacts.dashboards.length > 0) && /* @__PURE__ */ u3("p", { class: "mg-hint", "data-testid": "artifacts", children: [
      j3.artifacts.queries.length,
      " ",
      j3.artifacts.queries.length === 1 ? "query" : "queries",
      " and ",
      j3.artifacts.dashboards.length,
      " ",
      j3.artifacts.dashboards.length === 1 ? "dashboard" : "dashboards",
      " converted; they are listed in the report."
    ] })
  ] });
}
function Wizard({ x: x3, st }) {
  const j3 = st.job;
  const f4 = st.form;
  const stateOf = (n3) => n3 < st.step ? "done" : n3 === st.step ? "current" : "todo";
  const crumbs = [{ label: "Migration", onClick: () => x3.backToList() }, { label: j3?.name ?? "New migration" }];
  const showStep = (n3) => st.step === n3;
  return /* @__PURE__ */ u3("div", { class: "mg-page", "data-testid": "migrate", "data-view": "wizard", children: [
    /* @__PURE__ */ u3(
      PageHeader,
      {
        title: j3?.name ?? "New migration",
        breadcrumbs: crumbs,
        description: j3 ? `${stateText(j3.state)}. ${j3.spec.scope.data ? `${endpointText(j3.spec.source)} to ${endpointText(j3.spec.sink)}.` : "Queries and dashboards only."}` : "Four short steps. Nothing is contacted until you plan, and nothing is written until you confirm.",
        actions: j3 ? /* @__PURE__ */ u3(RowMenu, { label: "Migration actions", testId: "job-menu", items: [{ id: "delete", label: "Delete migration", danger: true, disabled: BUSY.includes(j3.state), onSelect: () => x3.askConfirm("delete") }] }) : void 0
      }
    ),
    /* @__PURE__ */ u3("nav", { class: "mg-steps", "aria-label": "Steps", children: ["Source", "What to move", "Plan", "Run", "Verify and report"].map((t3, i4) => {
      const n3 = i4 + 1, locked = n3 > 2 && !j3;
      return /* @__PURE__ */ u3("button", { type: "button", class: "mg-stepbtn", "data-testid": `step-${n3}`, "aria-current": st.step === n3 ? "step" : void 0, disabled: locked, onClick: () => x3.setStep(n3), children: [
        /* @__PURE__ */ u3("span", { children: n3 }),
        t3
      ] }, t3);
    }) }),
    /* @__PURE__ */ u3(Problem, { st }),
    st.tool ? /* @__PURE__ */ u3(Tools, { x: x3, st }) : /* @__PURE__ */ u3(b, { children: [
      showStep(1) && /* @__PURE__ */ u3(Step, { n: 1, title: "Source", hint: "Choose the system the data comes from and how to reach it.", state: stateOf(1), testId: "step-source", children: j3 ? /* @__PURE__ */ u3("p", { class: "mg-hint", children: [
        endpointText(j3.spec.source),
        " (",
        j3.spec.source.type ?? "data source",
        "). A migration cannot change its source after it is created."
      ] }) : /* @__PURE__ */ u3(b, { children: [
        /* @__PURE__ */ u3(Input, { label: "Name", "data-testid": "name", value: f4.name, placeholder: "Splunk web logs to OpenSearch", onInput: (e3) => x3.setName(e3.currentTarget.value) }),
        /* @__PURE__ */ u3(Connection, { x: x3, st, w: "source" }),
        /* @__PURE__ */ u3("div", { children: /* @__PURE__ */ u3(Button, { "data-testid": "next-1", onClick: () => x3.setStep(2), disabled: !f4.name.trim(), children: "Continue" }) })
      ] }) }),
      showStep(2) && /* @__PURE__ */ u3(Step, { n: 2, title: "What to move", hint: "Pick the content, the time range and the target.", state: stateOf(2), testId: "step-scope", children: j3 ? /* @__PURE__ */ u3("p", { class: "mg-hint", "data-testid": "scope-summary", children: [
        [j3.spec.scope.data && "data", j3.spec.scope.queries && "queries", j3.spec.scope.dashboards && "dashboards"].filter(Boolean).join(", "),
        j3.spec.selection.from ? `, from ${j3.spec.selection.from} to ${j3.spec.selection.to || "the end"}` : "",
        ". Target: ",
        endpointText(j3.spec.sink),
        "."
      ] }) : /* @__PURE__ */ u3(b, { children: [
        /* @__PURE__ */ u3("fieldset", { class: "mg-fs", children: [
          /* @__PURE__ */ u3("legend", { class: "mg-legend", children: "Content" }),
          /* @__PURE__ */ u3("div", { class: "mg-types", children: [
            /* @__PURE__ */ u3(Checkbox, { label: "Data", description: "Logs, traces and metrics, converted to the OpenTelemetry model.", "data-testid": "scope-data", checked: f4.scope.data, onChange: () => x3.setScope("data", !f4.scope.data) }),
            /* @__PURE__ */ u3(Checkbox, { label: "Queries", description: "Convert saved searches and alert queries; unsupported parts are reported.", "data-testid": "scope-queries", checked: f4.scope.queries, onChange: () => x3.setScope("queries", !f4.scope.queries) }),
            /* @__PURE__ */ u3(Checkbox, { label: "Dashboards", description: "Convert Grafana, OpenSearch Dashboards or Splunk dashboards so they open in Dashboards.", "data-testid": "scope-dashboards", checked: f4.scope.dashboards, onChange: () => x3.setScope("dashboards", !f4.scope.dashboards) })
          ] })
        ] }),
        f4.scope.data && /* @__PURE__ */ u3(b, { children: [
          /* @__PURE__ */ u3("fieldset", { class: "mg-fs", children: [
            /* @__PURE__ */ u3("legend", { class: "mg-legend", children: "Time range" }),
            /* @__PURE__ */ u3("div", { class: "mg-types mg-types-row", children: [["24h", "Last 24 hours"], ["7d", "Last 7 days"], ["30d", "Last 30 days"], ["all", "Everything"], ["custom", "Custom"]].map(([id, l3]) => /* @__PURE__ */ u3(Radio, { name: "mg-range", label: l3, "data-testid": `range-${id}`, checked: f4.range === id, onChange: () => x3.setRange(id) }, id)) })
          ] }),
          f4.range === "custom" && /* @__PURE__ */ u3("div", { class: "mg-grid", children: [
            /* @__PURE__ */ u3(Input, { label: "From (UTC)", "data-testid": "range-from", value: f4.from, placeholder: "2026-12-01T00:00:00Z", onInput: (e3) => x3.setTimes(e3.currentTarget.value, f4.to) }),
            /* @__PURE__ */ u3(Input, { label: "To (UTC)", "data-testid": "range-to", value: f4.to, placeholder: "2026-12-02T00:00:00Z", onInput: (e3) => x3.setTimes(f4.from, e3.currentTarget.value) })
          ] }),
          /* @__PURE__ */ u3(Input, { label: "Only these indices, tables or metrics (optional)", hint: "Comma separated, * matches anything. Empty moves everything the source offers.", "data-testid": "names", value: f4.names, onInput: (e3) => x3.setNames(e3.currentTarget.value) }),
          /* @__PURE__ */ u3(Connection, { x: x3, st, w: "sink" })
        ] }),
        /* @__PURE__ */ u3("div", { children: /* @__PURE__ */ u3(Button, { "data-testid": "create", loading: st.busy === "create", onClick: () => void x3.create().catch(() => void 0), children: "Save and continue to plan" }) })
      ] }) }),
      showStep(3) && j3 && /* @__PURE__ */ u3(Step, { n: 3, title: "Plan", hint: "A dry run: see what would move, before anything does.", state: stateOf(3), testId: "step-plan", children: [
        j3.spec.scope.data ? /* @__PURE__ */ u3(PlanStep, { x: x3, st, j: j3 }) : /* @__PURE__ */ u3("p", { class: "mg-hint", children: "This migration has no data to plan." }),
        (j3.spec.scope.queries || j3.spec.scope.dashboards) && /* @__PURE__ */ u3("div", { class: "mg-row", "data-testid": "content-tools", children: [
          j3.spec.scope.queries && /* @__PURE__ */ u3(Button, { variant: "outline", "data-testid": "open-queries", onClick: () => x3.openTool("queries"), children: [
            "Convert queries (",
            j3.artifacts.queries.length,
            ")"
          ] }),
          j3.spec.scope.dashboards && /* @__PURE__ */ u3(Button, { variant: "outline", "data-testid": "open-dashboards", onClick: () => x3.openTool("dashboards"), children: [
            "Import dashboards (",
            j3.artifacts.dashboards.length,
            ")"
          ] })
        ] }),
        j3.spec.scope.data && /* @__PURE__ */ u3("div", { children: /* @__PURE__ */ u3(Button, { variant: "ghost", "data-testid": "next-3", onClick: () => x3.setStep(4), children: "Continue to run" }) })
      ] }),
      showStep(4) && j3 && /* @__PURE__ */ u3(Step, { n: 4, title: "Run", hint: "Moves the data in the background. You can leave this page, pause and resume.", state: stateOf(4), testId: "step-run", children: /* @__PURE__ */ u3(RunStep, { x: x3, st, j: j3 }) }),
      showStep(5) && j3 && /* @__PURE__ */ u3(Step, { n: 5, title: "Verify and report", hint: "Check the target against the source, then keep the report.", state: stateOf(5), testId: "step-verify", children: /* @__PURE__ */ u3(VerifyStep, { x: x3, st, j: j3 }) })
    ] }),
    st.tool && /* @__PURE__ */ u3("div", { children: /* @__PURE__ */ u3(Button, { variant: "ghost", "data-testid": "close-tool", onClick: () => x3.closeTool(), children: "Back" }) }),
    /* @__PURE__ */ u3(
      Dialog,
      {
        open: st.confirm === "run",
        onClose: () => x3.askConfirm(""),
        title: j3?.state === "paused" || j3?.state === "failed" ? "Resume the migration?" : "Start the migration?",
        description: j3 ? `This writes about ${num(j3.plan?.estimatedRecords ?? 0)} records into ${endpointText(j3.spec.sink)}. Writes are idempotent, so running again never duplicates data.` : "",
        actions: /* @__PURE__ */ u3(b, { children: [
          /* @__PURE__ */ u3(Button, { variant: "ghost", "data-testid": "run-cancel", onClick: () => x3.askConfirm(""), children: "Not yet" }),
          /* @__PURE__ */ u3(Button, { "data-testid": "run-confirm", onClick: () => void x3.run(j3?.state === "completed").catch(() => void 0), children: j3?.state === "paused" || j3?.state === "failed" ? "Resume" : "Start" })
        ] })
      }
    ),
    /* @__PURE__ */ u3(
      Dialog,
      {
        open: st.confirm === "cancel",
        onClose: () => x3.askConfirm(""),
        title: "Cancel this migration?",
        description: "It stops for good and its progress is discarded. Data already written stays in the target.",
        actions: /* @__PURE__ */ u3(b, { children: [
          /* @__PURE__ */ u3(Button, { variant: "ghost", onClick: () => x3.askConfirm(""), children: "Keep it" }),
          /* @__PURE__ */ u3(Button, { variant: "danger", "data-testid": "cancel-confirm", onClick: () => void x3.cancel().catch(() => void 0), children: "Cancel migration" })
        ] })
      }
    ),
    /* @__PURE__ */ u3(
      Dialog,
      {
        open: st.confirm === "delete",
        onClose: () => x3.askConfirm(""),
        title: "Delete this migration?",
        description: "The record, its saved credentials and its progress are removed. Data already in the target stays.",
        actions: /* @__PURE__ */ u3(b, { children: [
          /* @__PURE__ */ u3(Button, { variant: "ghost", onClick: () => x3.askConfirm(""), children: "Keep it" }),
          /* @__PURE__ */ u3(Button, { variant: "danger", "data-testid": "delete-confirm", onClick: () => void x3.remove().catch(() => void 0), children: "Delete" })
        ] })
      }
    )
  ] });
}
var HEAD = /* @__PURE__ */ u3(PageHeader, { title: "Migration", description: "Move logs, traces and metrics from another system into OpenTelemetry storage, and convert queries and dashboards." });
function Migrate({ x: x3 }) {
  const st = useStore(x3);
  if (st.loading) return /* @__PURE__ */ u3("div", { class: "mg-page", "data-testid": "migrate", "data-loading": "true", children: [
    HEAD,
    /* @__PURE__ */ u3(Skeleton, { lines: 5 })
  ] });
  if (!st.isAdmin) return /* @__PURE__ */ u3("div", { class: "mg-page", "data-testid": "migrate", children: [
    HEAD,
    /* @__PURE__ */ u3(Alert, { tone: "warning", title: "Administrators only", children: "Migration reads from one system and writes into another, so only an administrator can use this page." })
  ] });
  if (st.setupError) return /* @__PURE__ */ u3("div", { class: "mg-page", "data-testid": "migrate", children: [
    HEAD,
    /* @__PURE__ */ u3(ErrorState, { title: "Could not load migrations", message: st.setupError, onRetry: () => void x3.init() })
  ] });
  if (st.tool && st.view === "list") return /* @__PURE__ */ u3("div", { class: "mg-page", "data-testid": "migrate", "data-view": "tool", children: [
    HEAD,
    /* @__PURE__ */ u3(Tools, { x: x3, st }),
    /* @__PURE__ */ u3("div", { children: /* @__PURE__ */ u3(Button, { variant: "ghost", "data-testid": "close-tool", onClick: () => x3.closeTool(), children: "Back" }) })
  ] });
  return st.view === "wizard" ? /* @__PURE__ */ u3(Wizard, { x: x3, st }) : /* @__PURE__ */ u3(List, { x: x3, st });
}

// tests/views/harness.tsx
import { Window } from "happy-dom";

// ../../../node_modules/preact/test-utils/dist/testUtils.mjs
function n2() {
  return l.t = l.debounceRendering, l.debounceRendering = function(n3) {
    return l.o = n3;
  }, function() {
    return l.o && l.o();
  };
}
var r3 = function(t3) {
  return null != t3 && "function" == typeof t3.then;
};
var o3 = 0;
function u4(u5) {
  if (++o3 > 1) {
    try {
      var e3 = u5();
      if (r3(e3)) return e3.then(function() {
        --o3;
      }, function(t3) {
        throw --o3, t3;
      });
    } catch (t3) {
      throw --o3, t3;
    }
    return --o3, Promise.resolve();
  }
  var f4, c3, a3 = l.requestAnimationFrame, l3 = n2();
  l.requestAnimationFrame = function(t3) {
    return f4 = t3;
  };
  var h3, v3, y3 = function() {
    try {
      for (l3(); f4; ) c3 = f4, f4 = null, c3(), l3();
    } catch (t3) {
      h3 || (h3 = t3);
    } finally {
      i3();
    }
    l.requestAnimationFrame = a3, --o3;
  };
  try {
    v3 = u5();
  } catch (t3) {
    h3 = t3;
  }
  if (r3(v3)) return v3.then(y3, function(t3) {
    throw y3(), t3;
  });
  if (y3(), h3) throw h3;
  return Promise.resolve();
}
function i3() {
  l.o && (l.o(), delete l.o), void 0 !== l.t ? (l.debounceRendering = l.t, delete l.t) : l.debounceRendering = void 0;
}

// tests/views/harness.tsx
var win = new Window({ url: "http://localhost/" });
var g3 = globalThis;
for (const k3 of ["document", "Node", "Element", "HTMLElement", "Event", "KeyboardEvent", "MouseEvent", "CSSStyleSheet", "requestAnimationFrame", "location", "sessionStorage"]) {
  try {
    g3[k3] = win[k3];
  } catch {
  }
}
g3.window = win;
var doc = win.document;
var anchor = doc.createElement("button");
doc.body.appendChild(anchor);
anchor.focus();
async function mountShadow(vnode) {
  const host = doc.createElement("div");
  doc.body.appendChild(host);
  const shadow = host.attachShadow({ mode: "open" });
  const release = adoptStyles(shadow);
  const m2 = doc.createElement("div");
  shadow.appendChild(m2);
  await u4(() => {
    B(/* @__PURE__ */ u3(Root, { children: vnode }), m2);
  });
  await settle();
  return {
    host,
    shadow,
    q: (s3) => shadow.querySelector(s3),
    qa: (s3) => Array.from(shadow.querySelectorAll(s3)),
    text: () => shadow.textContent ?? "",
    unmount: () => {
      B(null, m2);
      release();
      host.remove();
    }
  };
}
var settle = async () => {
  for (let i4 = 0; i4 < 6; i4++) await u4(async () => {
    await new Promise((r4) => setTimeout(r4, 0));
  });
};
var fire = (el, type2, init = {}) => u4(() => {
  el.dispatchEvent(new (type2.startsWith("key") ? win.KeyboardEvent : win.Event)(type2, { bubbles: true, cancelable: true, ...init }));
});
var click = async (el) => {
  el.focus?.();
  await fire(el, "click");
  await settle();
};
var type = async (el, v3) => {
  await u4(() => {
    el.value = v3;
    el.dispatchEvent(new win.Event("input", { bubbles: true }));
  });
};

// tests/views/migrate.spec.tsx
var pick = async (el) => {
  await fire(el, "change");
  await settle();
};
var choose = async (el, v3) => {
  el.value = v3;
  await pick(el);
};
var types = {
  sources: [
    { id: "splunk", label: "Splunk", owner: "builtin", signals: ["logs"], configSchema: { required: ["baseUrl"], properties: { baseUrl: { type: "string" } } }, credentialSchema: { properties: { token: { type: "string" } } } },
    { id: "opensearch", label: "OpenSearch", owner: "builtin", signals: ["logs", "traces"], configSchema: { required: ["baseUrl"], properties: { baseUrl: { type: "string" } } }, credentialSchema: { properties: { password: { type: "string" } } } }
  ],
  sinks: [{ id: "opensearch", label: "OpenSearch", owner: "builtin", signals: ["logs", "traces", "metrics"], configSchema: { required: ["baseUrl"], properties: { baseUrl: { type: "string" } } } }],
  translators: [{ id: "spl-ppl", from: "spl", to: "ppl" }],
  importers: [{ id: "grafana", label: "Grafana dashboard JSON", format: "grafana" }],
  datasourceTypes: ["opensearch"]
};
var SECRET = "tok-VERY-secret-value";
function backend(opts = {}) {
  const calls = [];
  let job = null;
  const jobs = opts.jobs ?? [];
  const reply = (status, body) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  const fetch2 = async (path, init = {}) => {
    const method = init.method ?? "GET", body = init.body ? JSON.parse(init.body) : void 0;
    calls.push({ method, path, body });
    if (path === "/v1/migrate/types") return opts.failTypes ? reply(500, { code: "boom", message: "the server is down" }) : reply(200, types);
    if (path === "/v1/migrate/jobs" && method === "GET") return reply(200, { items: jobs });
    if (path === "/v1/migrate/jobs" && method === "POST") {
      const b2 = body;
      job = { id: "mj_abc123", name: b2.name, state: "draft", spec: { ...b2, source: { ...b2.source, credentials: void 0, credentialRef: b2.source?.credentials ? "migrate/mj_abc123/source" : void 0 } }, artifacts: { queries: [], dashboards: [] }, createdBy: "admin", createdAt: "2026-12-27T00:00:00Z", updatedAt: "2026-12-27T00:00:00Z" };
      jobs.unshift(job);
      return reply(201, job);
    }
    if (path.endsWith("/plan")) {
      job = { ...job, state: "planned", plan: { streams: [{ stream: { signal: "logs", name: "web-logs", est: 1200 }, from: "a", to: "b", windows: 24 }], tasks: 24, estimatedRecords: 1200, estimatedBySignal: { logs: 1200 }, warnings: ["index web-logs has no trace ids"] } };
      return reply(200, job);
    }
    if (path.endsWith("/run")) {
      job = { ...job, state: "running", progress: { tasks: 24, done: 6, skipped: 0, failed: 0, records: { logs: 300 } } };
      return reply(202, job);
    }
    if (path.endsWith("/pause")) {
      job = { ...job, state: "paused" };
      return reply(202, job);
    }
    if (path.endsWith("/verify")) {
      job = { ...job, state: "completed", verify: { state: "done", report: { ok: true, counts: [{ signal: "logs", source: 1200, sink: 1200, ok: true }], samples: [{ stream: "web-logs", checked: 20, missing: 0, nDiffs: 0 }] } } };
      return reply(202, job);
    }
    if (path.endsWith("/report")) return reply(200, { kind: "nebula.migration-report", job });
    if (path === "/v1/migrate/queries/translate") return reply(200, { text: "source = web | where status >= 500", status: "approximate", report: { items: [{ status: "approximate", message: "stats count is rewritten" }] } });
    if (path === "/v1/migrate/dashboards/import") {
      const save = body?.save === true;
      return reply(200, { dashboards: [{ id: "svc", name: "Service overview", panels: 9, skipped: [{ title: "Topology", reason: "nodeGraph" }], placeholders: [{ name: "DS_PROM", kind: "prometheus", source: "prometheus" }], saved: save, ...save ? { savedId: "svc", open: "/dashboards/svc" } : {} }], report: { items: [{ status: "unsupported", path: "Topology", message: "skipped" }] }, status: "unsupported", unbound: ["DS_PROM"] });
    }
    return reply(404, { code: "not_found", message: "no route " + path });
  };
  const nav = [];
  const ctx = { user: { roles: ["admin"] }, log: { warn: () => void 0 }, ui: { navigate: (p3) => nav.push(p3) }, api: { fetch: fetch2 }, data: { listDatasources: async () => [{ id: "ds1", name: "prod-os", type: "opensearch" }] } };
  return { ctx, calls, nav };
}
var mount = async (b2) => {
  const x3 = createStore(b2.ctx);
  const m2 = await mountShadow(/* @__PURE__ */ u3(Migrate, { x: x3 }));
  void x3.init();
  await settle();
  return { m: m2, x: x3 };
};
test("Migration: no migrations is an empty state with a way forward, not a grey sentence", async () => {
  const b2 = backend();
  const { m: m2 } = await mount(b2);
  assert.match(m2.q("h1").textContent, /Migration/);
  assert.match(m2.text(), /No migrations yet/);
  assert.equal(m2.qa('[data-testid="empty-new"]').length, 1);
  assert.equal(m2.qa("input[type=checkbox]:not(.nb-checkbox)").length, 0, "no native checkbox");
  m2.unmount();
});
test("Migration: a failing load shows the error with Try again; non admins are told why", async () => {
  const bad = await mount(backend({ failTypes: true }));
  assert.match(bad.m.text(), /Could not load migrations/);
  assert.match(bad.m.text(), /the server is down/);
  assert.equal(bad.m.qa('[data-testid="retry"]').length, 1);
  bad.m.unmount();
  const b2 = backend();
  b2.ctx.user.roles = ["viewer"];
  const x3 = createStore(b2.ctx);
  const m2 = await mountShadow(/* @__PURE__ */ u3(Migrate, { x: x3 }));
  void x3.init();
  await settle();
  assert.match(m2.text(), /Administrators only/);
  assert.equal(b2.calls.length, 0, "a non admin triggers no API call");
  m2.unmount();
});
test("Migration: the wizard goes from a new connection to plan, run, pause, verify and a downloadable report; credentials stay out of the summary", async () => {
  const b2 = backend();
  const { m: m2, x: x3 } = await mount(b2);
  await click(m2.q('[data-testid="new-migration"]'));
  assert.equal(m2.qa('[data-testid="step-source"]').length, 1);
  await type(m2.q('[data-testid="name"]'), "Splunk web to OpenSearch");
  await pick(m2.q('[data-testid="source-type-splunk"]'));
  assert.equal(m2.q('[data-testid="source-mode-new"]').checked, true, "no data source of that type: new connection is preselected");
  assert.equal(m2.q('[data-testid="source-mode-datasource"]').hasAttribute("disabled"), true);
  await type(m2.q('[data-testid="source-cfg-baseUrl"]'), "https://splunk.example:8089");
  const cred = m2.q('[data-testid="source-cred-token"]');
  assert.equal(cred.type, "password", "credentials are masked");
  await type(cred, SECRET);
  assert.ok(!JSON.stringify(x3.summary()).includes(SECRET), "summary (agent context) never holds a credential");
  await click(m2.q('[data-testid="next-1"]'));
  await pick(m2.q('[data-testid="sink-type-opensearch"]'));
  assert.equal(m2.q('[data-testid="sink-mode-datasource"]').checked, true, "a matching data source exists: reuse is the default");
  await choose(m2.q('[data-testid="sink-ds"]'), "ds1");
  await pick(m2.q('[data-testid="range-7d"]'));
  await click(m2.q('[data-testid="create"]'));
  const made = b2.calls.find((c3) => c3.method === "POST" && c3.path === "/v1/migrate/jobs").body;
  assert.equal(made.source.type, "splunk");
  assert.equal(made.source.credentials.token, SECRET, "the credential is sent once, to the server vault");
  assert.equal(made.sink.datasourceId, "ds1");
  assert.equal(made.selection.from, "-168h");
  assert.ok(!JSON.stringify(x3.get().form).includes(SECRET), "the form forgets the credential after the job exists");
  assert.ok(!JSON.stringify(x3.get().jobs).includes(SECRET));
  assert.equal(m2.qa('[data-testid="step-plan"]').length, 1);
  await click(m2.q('[data-testid="plan-run"]'));
  assert.match(m2.q('[data-testid="plan-summary"]').textContent, /1 stream, 1,200 estimated records, 24 tasks/);
  assert.match(m2.text(), /no trace ids/);
  assert.equal(m2.qa('[data-testid="plan-web-logs"]').length, 1);
  await click(m2.q('[data-testid="next-3"]'));
  await click(m2.q('[data-testid="run"]'));
  assert.match(m2.q('[role="dialog"]').textContent, /Start the migration\?/);
  assert.equal(b2.calls.some((c3) => c3.path.endsWith("/run")), false, "nothing runs before the person confirms");
  await click(m2.q('[data-testid="run-confirm"]'));
  assert.deepEqual(b2.calls.find((c3) => c3.path.endsWith("/run")).body, { confirm: true });
  assert.match(m2.q('[data-testid="progress-text"]').textContent, /6 of 24 tasks/);
  assert.equal(m2.q('[role="progressbar"]').getAttribute("aria-valuenow"), "6");
  await click(m2.q('[data-testid="pause"]'));
  assert.match(m2.q('[data-testid="job-state"]').textContent, /Paused/);
  assert.match(m2.text(), /Resume continues where it stopped/);
  await click(m2.q('[data-testid="step-5"]'));
  await click(m2.q('[data-testid="verify"]'));
  assert.equal(m2.q('[data-testid="verify-result"]').getAttribute("data-ok"), "true");
  assert.match(m2.q('[data-testid="count-logs"]').textContent, /1,200/);
  const rep = await x3.report();
  assert.equal(rep.kind, "nebula.migration-report");
  m2.unmount();
});
test("Migration: cancel and delete are destructive and ask first", async () => {
  const job = { id: "mj_run111", name: "Running one", state: "running", spec: { name: "Running one", scope: { data: true, queries: false, dashboards: false }, source: { type: "opensearch" }, sink: { type: "opensearch" }, selection: {}, run: {} }, plan: { streams: [], tasks: 4, estimatedRecords: 10, estimatedBySignal: {} }, progress: { tasks: 4, done: 1, skipped: 0, failed: 0, records: {} }, artifacts: { queries: [], dashboards: [] }, createdBy: "a", createdAt: "2026-12-27T00:00:00Z", updatedAt: "2026-12-27T00:00:00Z" };
  const b2 = backend({ jobs: [job] });
  const { m: m2, x: x3 } = await mount(b2);
  assert.match(m2.q('[data-testid="job-mj_run111"]').textContent, /Running one/);
  assert.match(m2.q('[data-testid="job-mj_run111"]').textContent, /Running/);
  await click(m2.q('[aria-label="Open Running one"]'));
  assert.equal(m2.qa('[data-testid="step-run"]').length, 1);
  await click(m2.q('[data-testid="cancel"]'));
  assert.match(m2.q('[role="dialog"]').textContent, /Cancel this migration\?/);
  assert.equal(b2.calls.some((c3) => c3.path.endsWith("/cancel")), false);
  x3.askConfirm("");
  m2.unmount();
});
test("Migration: dashboards need every data source name bound before they are saved, then open in Dashboards", async () => {
  const b2 = backend();
  const { m: m2, x: x3 } = await mount(b2);
  await click(m2.q('[data-testid="open-dashboards"]'));
  assert.equal(m2.qa('[data-testid="tool-dashboards"]').length, 1);
  await type(m2.q('[data-testid="di-content"]'), '{"title":"x"}');
  await click(m2.q('[data-testid="di-preview"]'));
  assert.match(m2.q('[data-testid="di-result"]').textContent, /Service overview/);
  assert.match(m2.q('[data-testid="di-report"]').textContent, /Topology/);
  assert.equal(m2.q('[data-testid="di-save"]').hasAttribute("disabled"), true, "unbound placeholder blocks the save");
  await choose(m2.q('[data-testid="di-bind-DS_PROM"]'), "ds1");
  assert.equal(m2.q('[data-testid="di-save"]').hasAttribute("disabled"), false);
  await click(m2.q('[data-testid="di-save"]'));
  const saved = b2.calls.filter((c3) => c3.path === "/v1/migrate/dashboards/import").at(-1).body;
  assert.deepEqual([saved.save, saved.bindings], [true, { DS_PROM: "ds1" }]);
  await click(m2.q('[data-testid="di-open-svc"]'));
  assert.deepEqual(b2.nav, ["/dashboards/svc"]);
  void x3;
  m2.unmount();
});
test("Migration: a query converts with its fidelity report", async () => {
  const b2 = backend();
  const { m: m2 } = await mount(b2);
  await click(m2.q('[data-testid="open-queries"]'));
  await type(m2.q('[data-testid="tq-text"]'), "index=web status>=500");
  await click(m2.q('[data-testid="tq-run"]'));
  assert.match(m2.q('[data-testid="tq-text-out"]').textContent, /where status >= 500/);
  assert.match(m2.q('[data-testid="tq-report"]').textContent, /stats count is rewritten/);
  m2.unmount();
});
