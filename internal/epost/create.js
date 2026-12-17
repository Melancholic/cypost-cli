// Accepts the three declarations on the caller's behalf and, if press is set, presses Create once.
// Evaluates to a function: (press) => problem, "" when all is well.
((press) => {
  for (const id of ["DATA_CORRECTNESS", "DATA_DANGEROUS_PROHIBITED", "TERMS"]) {
    const e = document.getElementById(id);
    if (!e) return "checkbox " + id + " is missing: the form has changed";
    if (!e.checked) e.click();
    if (!e.checked) return "checkbox " + id + " cannot be ticked";
  }
  if (document.getElementById("BL_ADD_ITEM_TO_CART").checked) return "the shipment would be added to the cart";
  if (!window.jQuery("#CreateCustomsDeclaration").valid())
    return "the form is not valid: " + window.jQuery("#CreateCustomsDeclaration").validate().errorList.map((x) => x.element.id + " " + x.message).join("; ");
  if (press) document.getElementById("SaveCustomsDeclaration").click();
  return "";
})
