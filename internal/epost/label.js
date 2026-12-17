// Asks the site for the label report of a created item and returns it as base64 PDF.
(async (item) => {
  const $ = window.jQuery;
  const pdf = async (url) => {
    const r = await fetch(url, { credentials: "same-origin" });
    if (!r.ok) throw new Error("HTTP " + r.status);
    const b = new Uint8Array(await r.arrayBuffer());
    if (String.fromCharCode(...b.slice(0, 5)) === "%PDF-") {
      let s = "";
      for (let i = 0; i < b.length; i += 8192) s += String.fromCharCode(...b.subarray(i, i + 8192));
      return { pdf: btoa(s) };
    }
    return { html: new TextDecoder().decode(b) };
  };
  let url = "";
  try {
    const a = await $.ajax({ type: "POST", url: $("#hiddenBuildReportUrl").val(), dataType: "json", contentType: "application/json; charset=utf-8",
      data: JSON.stringify({ ParamDictionary: { item }, ReportType: "Single", ReportName: "Label" }) });
    url = new URL(a.redirectUrl, location.href).href;
    const first = await pdf(url);
    if (first.pdf) return { url, pdf: first.pdf };
    // The page is a Telerik Reporting viewer: render the same report through its REST service.
    const m = first.html.match(/telerik_ReportViewer\((\{.*?\})\);/s);
    if (!m) return { url, error: "the label page did not offer a PDF" };
    const opts = JSON.parse(m[1]);
    const base = new URL(opts.serviceUrl.replace(/\/?$/, "/"), url).href;
    const post = async (path, body) => {
      const r = await fetch(base + path, { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
      if (!r.ok) throw new Error("HTTP " + r.status + " from " + path);
      return r.json();
    };
    const { clientId } = await post("clients", {});
    const { instanceId } = await post(`clients/${clientId}/instances`, { report: opts.reportSource.report, parameterValues: opts.reportSource.parameters || {} });
    const doc = `clients/${clientId}/instances/${instanceId}/documents`;
    const { documentId } = await post(doc, { format: "PDF", deviceInfo: {}, useCache: true });
    for (let i = 0; i < 60; i++) {
      const r = await fetch(base + `${doc}/${documentId}/info`, { credentials: "same-origin" });
      if (r.ok && (await r.json()).documentReady) {
        const out = await pdf(base + `${doc}/${documentId}`);
        if (out.pdf) return { url, pdf: out.pdf };
        break;
      }
      await new Promise((ok) => setTimeout(ok, 500));
    }
    return { url, error: "the label report did not produce a PDF" };
  } catch (e) {
    return { url, error: "could not download the label: " + (e.message || e.statusText || "unknown error") };
  }
})
