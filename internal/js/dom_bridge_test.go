package js

import (
	"strings"
	"testing"
)

func TestDOMQueriesAndIdentity(t *testing.T) {
	raw := `<!doctype html><html><head><title>Queries</title></head><body>
		<div id="x" class="card active primary">
			<span class="item a b">1</span>
			<span class="item b a">2</span>
			<p class="item a">3</p>
		</div>
		<script>
			var byId = document.getElementById("x");
			var byQS = document.querySelector("#x");
			console.log("identity:" + (byId === byQS));
			console.log("missingId:" + (document.getElementById("nope") === null));

			var allItems = document.querySelectorAll(".item");
			console.log("qsa:" + Array.isArray(allItems) + "|" + allItems.length + "|" + (allItems.item(1) === allItems[1]) + "|" + (allItems.item(99) === null));

			var spans = document.getElementsByTagName("SPAN");
			var allEls = document.getElementsByTagName("*");
			console.log("tags:" + spans.length + "|" + (allEls.length >= 6));

			var multi = document.getElementsByClassName("a b");
			var single = document.getElementsByClassName("item");
			console.log("classes:" + multi.length + "|" + single.length);
		</script>
	</body></html>`

	_, res := runPageHTML(t, raw, "https://example.com/", nil, nil)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	want := []string{
		"identity:true",
		"missingId:true",
		"qsa:true|3|true|true",
		"tags:2|true",
		"classes:2|3",
	}
	if strings.Join(res.ConsoleLogs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("logs mismatch:\n got: %v\nwant: %v", res.ConsoleLogs, want)
	}
}

func TestDOMCreationAndDocumentFragment(t *testing.T) {
	raw := `<!doctype html><html><body>
		<ul id="list"><li id="tail">tail</li></ul>
		<script>
			var frag = document.createDocumentFragment();
			var li1 = document.createElement("li");
			li1.id = "f1";
			li1.appendChild(document.createTextNode("one"));
			var cm = document.createComment("mid");
			var li2 = document.createElement("li");
			li2.id = "f2";
			li2.textContent = "two";
			frag.appendChild(li1);
			frag.appendChild(cm);
			frag.appendChild(li2);

			console.log("fragBefore:" + frag.nodeType + "|" + frag.nodeName + "|" + frag.childNodes.length);
			var ul = document.getElementById("list");
			ul.insertBefore(frag, document.getElementById("tail"));
			console.log("fragAfter:" + frag.childNodes.length);
			console.log("ulKids:" + ul.children.length + "|" + ul.childNodes.length);
			console.log("order:" + ul.children[0].id + "," + ul.children[1].id + "," + ul.children[2].id);
			console.log("byId:" + (document.getElementById("f1") === li1) + "|" + (document.getElementById("f2") === li2));
			console.log("comment:" + cm.nodeType + "|" + cm.nodeName + "|" + cm.nodeValue);
		</script>
	</body></html>`

	doc, res := runPageHTML(t, raw, "https://example.com/", nil, nil)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	if !res.Mutated {
		t.Fatal("expected Mutated=true")
	}
	if doc.GetElementByID("f1") < 0 || doc.GetElementByID("f2") < 0 {
		t.Fatal("fragment children should be indexed in doc.IDIndex")
	}
	want := []string{
		"fragBefore:11|#document-fragment|3",
		"fragAfter:0",
		"ulKids:3|4",
		"order:f1,f2,tail",
		"byId:true|true",
		"comment:8|#comment|mid",
	}
	if strings.Join(res.ConsoleLogs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("logs mismatch:\n got: %v\nwant: %v", res.ConsoleLogs, want)
	}
}

func TestDocumentPropertiesTitleCookiesAndCurrentScript(t *testing.T) {
	raw := `<!doctype html><html><head><title>Initial Title</title></head><body>
		<script id="s1">
			console.log("roots:" + (document.documentElement.tagName === "HTML") + "|" + (document.head.tagName === "HEAD") + "|" + (document.body.tagName === "BODY"));
			console.log("url:" + document.URL);
			console.log("titleBefore:" + document.title);
			document.title = "Updated Title";
			console.log("titleAfter:" + document.title + "|" + document.querySelector("head title").textContent);
			console.log("rsLoading:" + document.readyState);
			console.log("cs:" + (document.currentScript && document.currentScript.id));

			document.cookie = "a=1";
			document.cookie = "b=2; path=/";
			console.log("c1:" + document.cookie);
			document.cookie = "a=0; max-age=0";
			console.log("c2:" + document.cookie);

			document.addEventListener("DOMContentLoaded", function() {
				console.log("rsDCL:" + document.readyState + "|csNull:" + (document.currentScript === null));
			});
			window.addEventListener("load", function() {
				console.log("rsLoad:" + document.readyState);
			});
		</script>
	</body></html>`

	doc, res := runPageHTML(t, raw, "https://example.com/doc", nil, nil)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	if doc.Title != "Updated Title" {
		t.Fatalf("doc.Title not updated: got %q", doc.Title)
	}
	titleEl := doc.QuerySelector(doc.Head, "title")
	if doc.TextContent(titleEl) != "Updated Title" {
		t.Fatalf("<title> element text not updated: got %q", doc.TextContent(titleEl))
	}
	want := []string{
		"roots:true|true|true",
		"url:https://example.com/doc",
		"titleBefore:Initial Title",
		"titleAfter:Updated Title|Updated Title",
		"rsLoading:loading",
		"cs:s1",
		"c1:a=1; b=2",
		"c2:b=2",
		"rsDCL:interactive|csNull:true",
		"rsLoad:complete",
	}
	if strings.Join(res.ConsoleLogs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("logs mismatch:\n got: %v\nwant: %v", res.ConsoleLogs, want)
	}

	// Verify cookies are strictly isolated per page load.
	_, res2 := runPageHTML(t, `<html><body><script>console.log("c:" + document.cookie);</script></body></html>`, "https://example.com/doc", nil, nil)
	if len(res2.ConsoleLogs) != 1 || res2.ConsoleLogs[0] != "c:" {
		t.Fatalf("cookies leaked across pages: %v", res2.ConsoleLogs)
	}
}

func TestElementClassListAttributesAndDataset(t *testing.T) {
	raw := `<html><body>
		<div id="box" class="alpha beta" data-user-id="42" data-theme="dark"></div>
		<script>
			var el = document.getElementById("box");
			console.log("meta:" + el.nodeType + "|" + el.nodeName + "|" + el.tagName + "|" + el.id + "|" + el.className);

			el.classList.add("gamma", "alpha");
			el.classList.remove("beta");
			var t1 = el.classList.toggle("delta");
			var t2 = el.classList.toggle("delta", true);
			var t3 = el.classList.toggle("delta", false);
			console.log("cl:" + t1 + "|" + t2 + "|" + t3 + "|" + el.classList.contains("gamma") + "|" + el.classList.contains("beta") + "|" + el.classList.length + "|" + el.className);

			console.log("attrNull:" + (el.getAttribute("nonexistent") === null));
			el.setAttribute("aria-label", "Main Box");
			console.log("attrSet:" + el.hasAttribute("aria-label") + "|" + el.getAttribute("aria-label"));
			el.removeAttribute("aria-label");
			console.log("attrRem:" + el.hasAttribute("aria-label") + "|" + (el.getAttribute("aria-label") === null));

			console.log("dsGet:" + el.dataset.userId + "|" + el.dataset.theme);
			el.dataset.firstName = "Ada";
			console.log("dsSet:" + el.getAttribute("data-first-name") + "|" + el.dataset.firstName);
			delete el.dataset.theme;
			console.log("dsDel:" + el.hasAttribute("data-theme") + "|" + (el.dataset.theme === undefined));
		</script>
	</body></html>`

	_, res := runPageHTML(t, raw, "https://example.com/", nil, nil)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	want := []string{
		"meta:1|DIV|DIV|box|alpha beta",
		"cl:true|true|false|true|false|2|alpha gamma",
		"attrNull:true",
		"attrSet:true|Main Box",
		"attrRem:false|true",
		"dsGet:42|dark",
		"dsSet:Ada|Ada",
		"dsDel:false|true",
	}
	if strings.Join(res.ConsoleLogs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("logs mismatch:\n got: %v\nwant: %v", res.ConsoleLogs, want)
	}
}

func TestElementInnerOuterHTMLAndTextContent(t *testing.T) {
	raw := `<html><body>
		<div id="wrap"><span id="before">B</span><div id="mid"><em>old</em></div><span id="after">A</span></div>
		<script>
			var mid = document.getElementById("mid");
			console.log("ihGet:" + mid.innerHTML);
			console.log("ohGet:" + mid.outerHTML);

			mid.innerHTML = '<p id="p1">hello &amp; <b>world</b></p><span id="p2">!</span>';
			console.log("ihSet:" + mid.innerHTML);
			console.log("siblings:" + document.getElementById("before").textContent + "|" + document.getElementById("after").textContent);
			console.log("reindexed:" + (document.getElementById("p1").tagName === "P") + "|" + (document.getElementById("p2").tagName === "SPAN"));

			var p1 = document.getElementById("p1");
			console.log("tc:" + p1.textContent + "|it:" + p1.innerText);
			p1.textContent = "plain";
			console.log("tcAfter:" + p1.innerHTML);
			p1.innerText = "inner";
			console.log("itAfter:" + p1.textContent);

			mid.outerHTML = '<section id="rep">replaced</section>';
			console.log("ohSet:" + (document.getElementById("mid") === null) + "|" + document.getElementById("rep").textContent + "|" + document.getElementById("wrap").children.length);
		</script>
	</body></html>`

	_, res := runPageHTML(t, raw, "https://example.com/", nil, nil)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	want := []string{
		`ihGet:<em>old</em>`,
		`ohGet:<div id="mid"><em>old</em></div>`,
		`ihSet:<p id="p1">hello &amp; <b>world</b></p><span id="p2">!</span>`,
		`siblings:B|A`,
		`reindexed:true|true`,
		`tc:hello & world|it:hello & world`,
		`tcAfter:plain`,
		`itAfter:inner`,
		`ohSet:true|replaced|3`,
	}
	if strings.Join(res.ConsoleLogs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("logs mismatch:\n got: %v\nwant: %v", res.ConsoleLogs, want)
	}
}

func TestStyleObjectSync(t *testing.T) {
	raw := `<html><body>
		<div id="s" style="color: red; --accent: #09f;"></div>
		<script>
			var el = document.getElementById("s");
			el.style.backgroundColor = "blue";
			el.style.fontSize = "14px";
			el.style.zIndex = "10";
			el.style.cssFloat = "left";
			el.style["margin-top"] = "4px";
			el.style.setProperty("--gap", "8px");

			console.log("props:" + [
				el.style.color,
				el.style.backgroundColor,
				el.style.fontSize,
				el.style.zIndex,
				el.style.cssFloat,
				el.style.getPropertyValue("margin-top"),
				el.style.getPropertyValue("--accent"),
				el.style.getPropertyValue("--gap")
			].join("|"));

			var removed = el.style.removeProperty("color");
			console.log("removed:" + removed + "|now:" + el.style.color);

			var attr = el.getAttribute("style");
			console.log("attrHas:" + (attr.indexOf("background-color: blue") >= 0) + "|" + (attr.indexOf("float: left") >= 0) + "|" + (attr.indexOf("--gap: 8px") >= 0) + "|" + (attr.indexOf("color: red") < 0));

			el.style.cssText = "display: flex; opacity: 0.5;";
			console.log("cssText:" + el.style.display + "|" + el.style.opacity + "|" + el.style.backgroundColor + "|" + el.style.cssText);
		</script>
	</body></html>`

	_, res := runPageHTML(t, raw, "https://example.com/", nil, nil)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	want := []string{
		"props:red|blue|14px|10|left|4px|#09f|8px",
		"removed:red|now:",
		"attrHas:true|true|true|true",
		"cssText:flex|0.5||display: flex; opacity: 0.5;",
	}
	if strings.Join(res.ConsoleLogs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("logs mismatch:\n got: %v\nwant: %v", res.ConsoleLogs, want)
	}
}

func TestDOMTraversalManipulationReappendCloneAndSelectors(t *testing.T) {
	raw := `<!doctype html><html><body>
		<div id="root" class="container">t0<p id="a" class="row">A</p><!--c--><p id="b" class="row special">B</p>t1</div>
		<script>
			var root = document.getElementById("root");
			var a = document.getElementById("a");
			var b = document.getElementById("b");

			console.log("docParent:" + (document.documentElement.parentNode === document) + "|" + (document.documentElement.parentElement === null));
			console.log("trav:" + [
				root.children.length,
				root.childNodes.length,
				root.firstChild.nodeType,
				root.lastChild.nodeType,
				root.firstElementChild.id,
				root.lastElementChild.id,
				a.nextSibling.nodeType,
				a.nextElementSibling.id,
				b.previousSibling.nodeType,
				b.previousElementSibling.id,
				a.parentNode === root,
				a.parentElement === root
			].join("|"));

			// removeChild + re-append: node must NOT be permanently destroyed and ID must re-index!
			var detached = root.removeChild(b);
			console.log("afterRemove:" + (detached === b) + "|" + (document.getElementById("b") === null) + "|" + b.isConnected);
			root.appendChild(detached);
			console.log("afterReappend:" + (document.getElementById("b") === b) + "|" + b.isConnected + "|" + b.textContent);

			// replaceChild & insertBefore & remove
			var c = document.createElement("p");
			c.id = "c";
			c.textContent = "C";
			root.insertBefore(c, b);
			var d = document.createElement("p");
			d.id = "d";
			d.textContent = "D";
			root.replaceChild(d, c);
			console.log("afterReplace:" + (document.getElementById("c") === null) + "|" + (document.getElementById("d") === d));
			d.remove();
			console.log("afterElRemove:" + (document.getElementById("d") === null));

			// cloneNode shallow vs deep
			var shallow = a.cloneNode(false);
			var deep = a.cloneNode(true);
			console.log("clone:" + shallow.tagName + "|" + shallow.textContent + "|" + deep.textContent);

			// matches, closest, contains
			console.log("sel:" + b.matches("p.row.special") + "|" + (b.closest(".container") === root) + "|" + root.contains(b) + "|" + b.contains(root));

			// insertAdjacentHTML
			a.insertAdjacentHTML("beforebegin", '<i id="adj1">1</i>');
			a.insertAdjacentHTML("afterbegin", '<i id="adj2">2</i>');
			a.insertAdjacentHTML("beforeend", '<i id="adj3">3</i>');
			a.insertAdjacentHTML("afterend", '<i id="adj4">4</i>');
			console.log("adj:" + [
				document.getElementById("adj1").nextElementSibling.id,
				a.firstElementChild.id,
				a.lastElementChild.id,
				a.nextElementSibling.id
			].join("|"));
		</script>
	</body></html>`

	_, res := runPageHTML(t, raw, "https://example.com/", nil, nil)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	want := []string{
		"docParent:true|true",
		"trav:2|5|3|3|a|b|8|b|8|a|true|true",
		"afterRemove:true|true|false",
		"afterReappend:true|true|B",
		"afterReplace:true|true",
		"afterElRemove:true",
		"clone:P||A",
		"sel:true|true|true|false",
		"adj:a|adj2|adj3|adj4",
	}
	if strings.Join(res.ConsoleLogs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("logs mismatch:\n got: %v\nwant: %v", res.ConsoleLogs, want)
	}
}

func TestReflectedProperties(t *testing.T) {
	raw := `<html><body>
		<input id="inp" type="checkbox" value="init" checked>
		<a id="lnk" href="/docs">Docs</a>
		<img id="pic" src="/img.png">
		<button id="btn" disabled>Go</button>
		<div id="hid" hidden>Secret</div>
		<script>
			var inp = document.getElementById("inp");
			var lnk = document.getElementById("lnk");
			var pic = document.getElementById("pic");
			var btn = document.getElementById("btn");
			var hid = document.getElementById("hid");

			console.log("init:" + [inp.value, inp.checked, lnk.href, pic.src, btn.disabled, hid.hidden].join("|"));

			inp.value = "next";
			inp.checked = false;
			lnk.href = "https://other.test/p";
			pic.src = "/pic2.jpg";
			btn.disabled = false;
			hid.hidden = false;

			console.log("after:" + [
				inp.value,
				inp.checked,
				inp.hasAttribute("checked"),
				lnk.href,
				pic.src,
				btn.disabled,
				btn.hasAttribute("disabled"),
				hid.hidden,
				hid.hasAttribute("hidden")
			].join("|"));
		</script>
	</body></html>`

	_, res := runPageHTML(t, raw, "https://example.com/base/", nil, nil)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	want := []string{
		"init:init|true|https://example.com/docs|https://example.com/img.png|true|true",
		"after:next|false|false|https://other.test/p|https://example.com/pic2.jpg|false|false|false|false",
	}
	if strings.Join(res.ConsoleLogs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("logs mismatch:\n got: %v\nwant: %v", res.ConsoleLogs, want)
	}
}

func TestDOMEventsPropagationOnceCancelAndCustomEvent(t *testing.T) {
	raw := `<html><body>
		<div id="parent"><button id="child">Click</button></div>
		<script>
			var parent = document.getElementById("parent");
			var child = document.getElementById("child");
			var trace = [];

			// Capture -> target -> bubble -> document -> window
			window.addEventListener("ping", function(e) { trace.push("win-cap:" + e.eventPhase); }, true);
			document.addEventListener("ping", function(e) { trace.push("doc-cap:" + e.eventPhase); }, { capture: true });
			parent.addEventListener("ping", function(e) { trace.push("par-cap:" + e.eventPhase); }, true);
			child.addEventListener("ping", function(e) { trace.push("tgt:" + e.eventPhase + ":" + e.detail.n); });
			parent.addEventListener("ping", function(e) { trace.push("par-bub:" + e.eventPhase); });
			document.addEventListener("ping", function(e) { trace.push("doc-bub:" + e.eventPhase); });
			window.addEventListener("ping", function(e) { trace.push("win-bub:" + e.eventPhase); });

			var removable = function() { trace.push("removed"); };
			child.addEventListener("ping", removable);
			child.removeEventListener("ping", removable);

			child.addEventListener("ping", function() { trace.push("once"); }, { once: true });

			var ev1 = new CustomEvent("ping", { bubbles: true, cancelable: true, detail: { n: 7 } });
			var res1 = child.dispatchEvent(ev1);
			console.log("ev1:" + res1 + "|" + trace.join(","));

			// Second dispatch: once listener must not fire again
			trace = [];
			child.dispatchEvent(new CustomEvent("ping", { bubbles: false, detail: { n: 8 } }));
			console.log("ev2:" + trace.join(","));

			// preventDefault & stopPropagation
			var pdTarget = document.createElement("div");
			parent.appendChild(pdTarget);
			var parSaw = false;
			parent.addEventListener("cancelme", function() { parSaw = true; });
			pdTarget.addEventListener("cancelme", function(e) {
				e.preventDefault();
				e.stopPropagation();
			});
			var ce = new Event("cancelme", { bubbles: true, cancelable: true });
			var ok = pdTarget.dispatchEvent(ce);
			console.log("cancel:" + ok + "|" + ce.defaultPrevented + "|" + parSaw);

			// stopImmediatePropagation
			var imm = [];
			pdTarget.addEventListener("imm", function(e) { imm.push("first"); e.stopImmediatePropagation(); });
			pdTarget.addEventListener("imm", function() { imm.push("second"); });
			pdTarget.dispatchEvent(new Event("imm", { bubbles: true }));
			console.log("imm:" + imm.join(","));

			// click() + el.onclick
			var clicked = [];
			child.onclick = function(e) { clicked.push("onclick:" + e.type); };
			child.addEventListener("click", function() { clicked.push("listener"); });
			child.click();
			console.log("click:" + clicked.join(","));
		</script>
	</body></html>`

	_, res := runPageHTML(t, raw, "https://example.com/", nil, nil)
	if len(res.ScriptErrors) != 0 {
		t.Fatalf("unexpected script errors: %v", res.ScriptErrors)
	}
	want := []string{
		"ev1:true|win-cap:1,doc-cap:1,par-cap:1,tgt:2:7,once,par-bub:3,doc-bub:3,win-bub:3",
		"ev2:win-cap:1,doc-cap:1,par-cap:1,tgt:2:8",
		"cancel:false|true|false",
		"imm:first",
		"click:onclick:click,listener",
	}
	if strings.Join(res.ConsoleLogs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("logs mismatch:\n got: %v\nwant: %v", res.ConsoleLogs, want)
	}
}
