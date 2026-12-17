// Fills the ePost "Create Item Shipment" form and stops on the last step.
// It never ticks the declarations and never presses Create.
// Evaluates to a function: (job) => Promise<{ok, ...}>
(async (job) => {
  const $ = window.jQuery;
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const errors = [];
  const origShow = window.showErrorNotification;
  let step = "open the form";
  const fail = (msg) => { throw new Error(msg); };

  const until = async (test, what, ms = 45000) => {
    const end = Date.now() + ms;
    for (;;) {
      let v = false;
      try { v = test(); } catch (_) { /* not ready yet */ }
      if (v) return v;
      if (Date.now() > end) fail("timed out waiting for " + what);
      await sleep(100);
    }
  };
  // Dialogs and notifications are how the form refuses input.
  const complaints = () => {
    const dialogs = $(".k-dialog:visible .k-dialog-content, .k-dialog:visible .k-window-content")
      .map((_, e) => $(e).text().trim()).get();
    return [...new Set([...errors, ...dialogs])].filter(Boolean);
  };
  const check = () => { const c = complaints(); if (c.length) fail("the form says: " + c.join("; ")); };
  // Quiet = no request running and no option reload pending, for a while.
  const settle = async () => {
    let since = Date.now();
    const end = Date.now() + 60000;
    while (Date.now() - since < 700) {
      if ($.active > 0 || window.areShipmentOptionsLoading()) since = Date.now();
      if (Date.now() > end) fail("the site did not finish loading");
      await sleep(50);
    }
    check();
  };
  const w = (id, kind) => $("#" + id).data(kind) || fail("field " + id + " is missing: the form has changed");
  const wizard = () => w("customDeclarationWizard", "kendoWizard").currentStep.options.index;
  const next = async (button, from) => {
    $("#" + button)[0].click();
    const end = Date.now() + 30000;
    while (wizard() <= from) {
      check();
      if (Date.now() > end) fail("the form did not move on to the next step");
      await sleep(100);
    }
    await settle();
  };
  const text = (id, v) => {
    const e = document.getElementById(id) || fail("field " + id + " is missing: the form has changed");
    const k = $(e).data("kendoTextBox");
    if (k) { k.value(v); k.trigger("change"); } else { $(e).val(v); }
    $(e).trigger("change").trigger("blur");
    if ($(e).val() !== v) fail("field " + id + " did not accept " + JSON.stringify(v));
  };
  const number = (id, v) => {
    const k = w(id, "kendoNumericTextBox");
    k.value(v); k.trigger("change");
    if (Math.abs(Number(k.value()) - v) > 1e-9) fail("field " + id + " did not accept " + v);
  };
  const country = (id, c) => {
    const dd = w(id, "kendoDropDownList");
    const row = dd.dataSource.data().find((x) => String(x.Value) === String(c.id));
    if (!row) fail("the form does not offer " + c.name);
    if (row.Text !== c.name) fail(`country ${c.id} is now "${row.Text}", expected "${c.name}"`);
    dd.value(String(c.id));
    return dd;
  };
  const radio = (group, v, label) => {
    const el = document.querySelector(`input[name="${group}"][value="${v}"]`) || fail(`"${label}" is missing: the form has changed`);
    if (el.disabled || $(el).is("[disabled]")) fail(`"${label}" is not available for this country and weight`);
    const k = w(group, "kendoRadioGroup");
    k.value(v); k.trigger("change");
  };
  const phone = (id, errId, v) => {
    const e = document.getElementById(id);
    e.value = v;
    for (const t of ["keyup", "change", "blur"]) e.dispatchEvent(new Event(t, { bubbles: true }));
    const m = $("#" + errId).text().trim();
    if (m) fail(m + ": " + v);
  };
  const party = (prefix, p) => {
    text(prefix + "FIRST_NAME", p.first_name);
    text(prefix + "LAST_NAME", p.last_name);
    if (p.tax_id) text(prefix + "IDENTIFICATION_REFERENCE", p.tax_id);
    if (p.email) text(prefix + "EMAIL1", p.email);
    if (p.company) text(prefix + "ADDITIONAL_DATA1", p.company);
  };
  const premises = (prefix, p) => {
    if (p.number) text(prefix + "PREMISES2", p.number);
    if (p.flat) text(prefix + "PREMISES3", p.flat);
    if (p.building) text(prefix + "PREMISES4", p.building);
  };

  try {
    await until(() => $("#DestinationCountry").data("kendoDropDownList").dataSource.data().length > 100 &&
      $("#ddlCountry").data("kendoDropDownList").dataSource.data().length > 100 &&
      $("#AC_SENDER_LOCALITY_CODE").data("kendoComboBox").dataSource.data().length > 100, "the form to load");
    window.showErrorNotification = (t, m) => { errors.push(String(m || t).trim()); return origShow(t, m); };
    await settle();

    step = "item details";
    country("DestinationCountry", job.destination).trigger("change");
    await settle();
    radio("NatureTrnsctRadioGroup", job.nature, "nature of item");
    if (job.nature_other) text("AC_NATURE_OTHER", job.nature_other);
    if (job.documents.length) { const d = w("DocsChbxGroup", "kendoCheckBoxGroup"); d.value(job.documents); d.trigger("change"); }
    number("NC_MEASURED_GROSS_WEIGHT", job.gross_weight_kg);
    await settle();
    radio("CategoryRadioGroup", job.service, job.service_name);
    await settle();
    if (job.letter_size) { radio("LetterRadioGroup", job.letter_size, "letter size"); await settle(); }
    await next("ItemNextButton", 0);

    step = "options";
    const flat = () => Array.from(w("shipmentOptionsList", "kendoListView").dataItems())
      .flatMap((o) => [{ o, title: o.OptionTitle }, ...Array.from(o.SubOptions || []).map((s) => ({ o: s, title: o.OptionTitle }))])
      .map(({ o, title }) => ({ id: o.ProductId, title: title || "", description: o.OptionDescription || "", price_eur: o.OptionPrice, selected: !!o.IsSelected }));
    const toggle = async (id, on, label) => {
      if (flat().some((o) => o.id === id && o.selected === on)) return;
      document.getElementById("checkbox_" + id).click();
      await settle();
      if (!flat().some((o) => o.id === id && o.selected === on)) fail(`the form did not let cypost switch "${label}" ${on ? "on" : "off"}`);
    };
    for (const want of job.options) {
      const all = flat(), q = want.toLowerCase();
      const name = (o) => (o.title + " " + o.description).toLowerCase();
      let hit = all.filter((o) => o.description.toLowerCase() === q || o.title.toLowerCase() === q);
      if (!hit.length) hit = all.filter((o) => name(o).includes(q));
      const offered = all.map((o) => `"${o.description || o.title}"`).join(", ") || "none";
      if (hit.length !== 1) fail(`option "${want}" matches ${hit.length} entries; offered: ${offered}`);
      if (hit[0].id === 60) fail("use insured_value_eur for insurance");
      if (hit[0].id === 61) fail(`option "${want}" needs an amount, which cypost does not support yet`);
      await toggle(hit[0].id, true, want);
    }
    // Insurance: switched on only with an explicit amount. For some services the
    // post office makes it mandatory, and then the caller has to declare a value.
    const isOn = (id) => flat().some((o) => o.id === id && o.selected);
    if (flat().some((o) => o.id === 60)) {
      if (job.insured_value_eur && !isOn(60)) await toggle(60, true, "insurance");
      if (!job.insured_value_eur && isOn(60)) {
        document.getElementById("checkbox_60").click();
        await settle();
        if (isOn(60)) {
          const o = w("shipmentOptionsList", "kendoListView").dataItems().find((x) => x.ProductId === 60);
          fail(`insurance is mandatory for this shipment: set insured_value_eur (${o.FromAmount} to ${o.ToAmount})`);
        }
      }
      if (job.insured_value_eur) {
        number("InsuredValue", job.insured_value_eur);
        await settle();
      }
    } else if (job.insured_value_eur) fail("insurance is not offered for this shipment");
    const options = flat();
    if (wizard() === 1) await next("OptionsNextButton", 1);

    step = "content pieces";
    const grid = w("CustomsContentPiecesDetailsGrid", "kendoGrid");
    const items = [];
    for (const [i, it] of job.items.entries()) {
      step = "content piece " + (i + 1);
      const before = grid.dataSource.total();
      text("txtDescr", it.description);
      const hs = $("#AutoCompleteTariffHeading");
      let code = "";
      if (!hs.prop("readonly")) {
        // The form picks the HS code from the description; it cannot be typed in.
        $("#SearchHSCode")[0].click();
        await settle();
        code = String(hs.val() || "");
        if (!code) fail(`no HS code found for "${it.description}", use a more detailed description`);
        if (it.hs_code && it.hs_code.slice(0, 6) !== code.slice(0, 6))
          fail(`the form chose HS code ${code} for "${it.description}", but the input says ${it.hs_code}; adjust the description`);
      }
      country("ddlCountry", it.origin).trigger("change");
      number("txtNumberOfUnits", it.quantity);
      number("txtDeclaredValueAmount", it.unit_value_eur);
      number("txtNetWeight", it.unit_weight_kg);
      $("#AddContentItem")[0].click();
      await until(() => complaints().length || grid.dataSource.total() === before + 1, "the item to be added");
      check();
      items.push({ description: it.description, hs_code: code });
      await settle();
    }
    await next("ContentPiecesNextButton", 2);

    step = "sender";
    const s = job.sender;
    party("AC_SENDER_", s);
    phone("AC_SENDER_TELEPHONE1", "sender-telephone1-error-msg", s.phone);
    const pc = w("AC_SENDER_LOCALITY_CODE", "kendoComboBox");
    pc.value(s.postal_code);
    if (pc.select() === -1) fail(`postal code ${s.postal_code} is not in the Cyprus Post list`);
    pc.trigger("change");
    await settle();
    const st = w("AC_SENDER_POSTAL_ADDRESS_PREMISES1", "kendoComboBox");
    const streets = Array.from(st.dataSource.data());
    const norm = (v) => String(v).trim().toLowerCase();
    const hit = streets.find((x) => norm(x.Value) === norm(s.street)) || streets.find((x) => norm(x.Text) === norm(s.street));
    if (!hit) {
      const head = norm(s.street).slice(0, 4);
      const near = streets.filter((x) => norm(x.Value).includes(head) || norm(x.Text).includes(head)).slice(0, 8).map((x) => x.Value);
      fail(`street "${s.street}" is not listed for ${s.postal_code}; ` +
        (near.length ? "similar: " + near.join(", ") : `for example: ${streets.slice(0, 5).map((x) => x.Value).join(", ")}`));
    }
    st.value(hit.Value); st.trigger("change");
    if (!st.value()) fail(`the form did not accept street "${s.street}"`);
    premises("AC_SENDER_POSTAL_ADDRESS_", s);
    await next("SenderNextButton", 3);

    step = "addressee";
    const r = job.recipient;
    party("AC_ADDRESSEE_", r);
    if (r.phone) phone("AC_ADDRESSEE_TELEPHONE1", "addressee-telephone1-error-msg", r.phone);
    text("AC_ADDRESSEE_LOCALITY_CODE", r.postal_code);
    text("AC_ADDRESSEE_LOCALITY_NAME", r.city);
    if (r.region) text("AC_ADDRESSEE_LOCALITY_REGION", r.region);
    text("AC_ADDRESSEE_POSTAL_ADDRESS_PREMISES1", r.street);
    premises("AC_ADDRESSEE_POSTAL_ADDRESS_", r);
    if (String(w("NC_ADDRESSEE_COUNTRY_ID", "kendoDropDownList").value()) !== String(job.destination.id)) fail("the addressee country differs from the destination");
    await next("AddresseeNextButton", 4);

    step = "summary";
    if ($("#SaveCustomsDeclaration").hasClass("k-disabled")) fail("the form refused the shipment without giving a reason");

    // Record what happens to the create request, so its outcome is never guessed.
    const state = (window.__cypost = { sent: false, done: false, error: "" });
    const isCreate = (x) => String(x.url).includes("/CreateCustomsDeclaration");
    $(document).ajaxSend((_, __, x) => { if (isCreate(x)) { state.sent = true; state.error = ""; } });
    $(document).ajaxSuccess((_, xhr, x) => {
      if (!isCreate(x)) return;
      const a = xhr.responseJSON || {};
      if (a.success === true) Object.assign(state, { done: true, barcode: a.generatedBarcode || "", item: String(a.ItemGuid || ""), post_reference: String(a.referenceNumber || ""), valid_until: String(a.dateUntil || "").replace(/^\s*valid until:?\s*/i, "") });
      else if (a.success === false) Object.assign(state, { sent: false, error: String(a.message || "the post office refused the shipment") });
      else state.error = "unexpected answer from the post office";
    });
    $(document).ajaxError((_, xhr, x) => { if (isCreate(x)) state.error = "the create request failed: HTTP " + xhr.status; });

    const money = (t) => { const m = String(t).replace(/,/g, "").match(/[0-9]+(\.[0-9]+)?/); return m ? Number(m[0]) : null; };
    return { ok: true, product: $("#summaryProductDescription").text().trim(), price_eur: money($("#summaryTotal").text()),
      options: options.filter((o) => o.selected).map((o) => o.description || o.title),
      offered_options: options.map((o) => ({ name: o.description || o.title, price_eur: o.price_eur })), items };
  } catch (e) {
    return { ok: false, step, error: e.message };
  }
})
