(function () {
  "use strict";

  var routes = [];
  try {
    routes = JSON.parse(document.getElementById("route-data").textContent || "[]");
  } catch (err) {
    routes = [];
  }

  var routeList = document.getElementById("route-list");
  var routeEmpty = document.getElementById("route-empty");
  var routeFilter = document.getElementById("route-filter");
  var methodFilter = document.getElementById("method-filter");
  var routeCount = document.getElementById("route-count");
  var serverURL = document.getElementById("server-url");
  var authorizeButton = document.getElementById("authorize-button");
  var authorizeLabel = document.getElementById("authorize-label");
  var authorizationDialog = document.getElementById("authorization-dialog");
  var globalTokenInput = document.getElementById("global-bearer-token");
  var globalBearerToken = "";

  var operations = [];
  var groups = [];

  serverURL.textContent = window.location.origin;

  function updateAuthorizationButton() {
    var authorized = globalBearerToken !== "";
    authorizeLabel.textContent = authorized ? "Authorized" : "Authorize";
    authorizeButton.classList.toggle("is-authorized", authorized);
    authorizeButton.setAttribute("aria-label", authorized ? "Bearer-Token gesetzt" : "Bearer-Token eingeben");
  }

  authorizeButton.addEventListener("click", function () {
    globalTokenInput.value = globalBearerToken;
    authorizationDialog.showModal();
    globalTokenInput.focus();
  });
  document.getElementById("authorization-close").addEventListener("click", function () {
    authorizationDialog.close();
  });
  document.getElementById("authorization-clear").addEventListener("click", function () {
    globalBearerToken = "";
    globalTokenInput.value = "";
    updateAuthorizationButton();
  });
  document.getElementById("authorization-save").addEventListener("click", function () {
    globalBearerToken = globalTokenInput.value.trim();
    updateAuthorizationButton();
    authorizationDialog.close();
  });

  function methodClass(method) {
    switch (String(method || "").toUpperCase()) {
      case "GET":
        return "method-get";
      case "POST":
        return "method-post";
      case "PUT":
        return "method-put";
      case "PATCH":
        return "method-patch";
      case "DELETE":
        return "method-delete";
      case "HEAD":
        return "method-head";
      case "OPTIONS":
        return "method-options";
      case "*":
        return "method-wildcard";
      default:
        return "method-other";
    }
  }

  function setMethodBadge(element, method) {
    var value = String(method || "").toUpperCase();
    element.textContent = value;
    element.className = "method " + methodClass(value);
  }

  function groupLabel(source) {
    switch (String(source || "").toUpperCase()) {
      case "VBXD":
        return "Systemrouten";
      case "VBB":
        return "VBB-API-Routen";
      case "SONSTIGE":
        return "Weitere Routen";
      default:
        return source ? source + "-Routen" : "Weitere Routen";
    }
  }

  function createLockIcon() {
    var lock = document.createElement("span");
    lock.className = "lock-icon";
    lock.title = "Authentifizierung erforderlich";
    lock.setAttribute("aria-label", "Authentifizierung erforderlich");
    return lock;
  }

  function parsePathParams(path) {
    var names = [];
    var regex = /\{([^{}]+)\}/g;
    var match;
    while ((match = regex.exec(path)) !== null) {
      if (names.indexOf(match[1]) === -1) {
        names.push(match[1]);
      }
    }
    if (path.split("/").indexOf("*") !== -1) {
      names.push("*");
    }
    return names;
  }

  function createDetailRow(label, value) {
    var row = document.createElement("div");
    row.className = "detail-row";

    var term = document.createElement("span");
    term.className = "detail-label";
    term.textContent = label;

    var desc = document.createElement("span");
    desc.className = "detail-value";
    desc.textContent = value;

    row.appendChild(term);
    row.appendChild(desc);
    return row;
  }

  function createField(labelText, control) {
    var label = document.createElement("label");
    label.className = "field";

    var span = document.createElement("span");
    span.className = "field-label";
    span.textContent = labelText;

    label.appendChild(span);
    label.appendChild(control);
    return label;
  }

  function createTextarea(id, rows, placeholder) {
    var element = document.createElement("textarea");
    element.id = id;
    element.rows = rows;
    element.placeholder = placeholder;
    element.spellcheck = false;
    return element;
  }

  function parseHeaderLines(text) {
    var headers = [];
    text.split(/\r?\n/).forEach(function (rawLine) {
      var line = rawLine.trim();
      if (!line) {
        return;
      }
      var separator = line.indexOf(":");
      if (separator <= 0) {
        throw new Error("Header-Zeile ohne gültigen Namen: " + line);
      }
      var name = line.slice(0, separator).trim();
      var value = line.slice(separator + 1).trim();
      if (!name) {
        throw new Error("Header-Name fehlt: " + line);
      }
      headers.push([name, value]);
    });
    return headers;
  }

  function buildOperation(route, index) {
    var entry = document.createElement("details");
    entry.className = "operation";
    entry.dataset.index = String(index);
    entry.dataset.method = String(route.method || "").toUpperCase();
    entry.dataset.search = [route.path, route.handler, route.source].join(" ").toLowerCase();

    var summary = document.createElement("summary");
    summary.className = "operation-summary";
    summary.title = "Endpunkt aufklappen";

    var badge = document.createElement("span");
    setMethodBadge(badge, route.method);

    var main = document.createElement("span");
    main.className = "operation-main";

    var path = document.createElement("code");
    path.className = "operation-path";
    path.textContent = route.path;

    var meta = document.createElement("span");
    meta.className = "operation-meta";
    meta.textContent = [route.handler || "–", route.source || "unbekannt"].join(" · ");

    main.appendChild(path);
    main.appendChild(meta);

    var chevron = document.createElement("span");
    chevron.className = "chevron";
    chevron.setAttribute("aria-hidden", "true");
    chevron.textContent = "▾";

    var controls = document.createElement("span");
    controls.className = "operation-controls";
    if (route.requireAuth) {
      controls.appendChild(createLockIcon());
    }
    controls.appendChild(chevron);

    summary.appendChild(badge);
    summary.appendChild(main);
    summary.appendChild(controls);
    entry.appendChild(summary);

    var body = document.createElement("div");
    body.className = "operation-body";

    var detail = document.createElement("div");
    detail.className = "route-detail";
    detail.appendChild(createDetailRow("Methode", String(route.method || "").toUpperCase()));
    detail.appendChild(createDetailRow("Pfad", route.path));
    detail.appendChild(createDetailRow("Handler", route.handler || "–"));
    detail.appendChild(createDetailRow("Herkunft", route.source || "unbekannt"));

    var paramNames = parsePathParams(route.path);
    detail.appendChild(createDetailRow(
      "Parameter",
      paramNames.length === 0
        ? "keine Pfad-Parameter"
        : paramNames.map(function (name) {
          return name === "*" ? "* (Restpfad)" : name;
        }).join(", ")
    ));
    body.appendChild(detail);

    var tester = document.createElement("div");
    tester.className = "tester";

    var testerTitle = document.createElement("h3");
    testerTitle.textContent = "Testclient";
    tester.appendChild(testerTitle);

    var hint = document.createElement("p");
    hint.className = "hint";
    hint.textContent = "Es wird nichts automatisch ausgeführt. Try it out öffnet die Felder, Execute sendet die Anfrage.";
    tester.appendChild(hint);

    var tryButton = document.createElement("button");
    tryButton.type = "button";
    tryButton.className = "try-button";
    tryButton.textContent = "Try it out";
    tester.appendChild(tryButton);

    var fields = document.createElement("div");
    fields.className = "request-fields";
    fields.hidden = true;

    var methodField = document.createElement("div");
    methodField.className = "field";
    var methodLabel = document.createElement("span");
    methodLabel.className = "field-label";
    methodLabel.textContent = "HTTP-Methode";
    methodField.appendChild(methodLabel);

    var wildcardMethod = null;
    if (route.method === "*") {
      wildcardMethod = document.createElement("select");
      wildcardMethod.id = "wildcard-method-" + index;
      ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"].forEach(function (value) {
        var option = document.createElement("option");
        option.value = value;
        option.textContent = value;
        wildcardMethod.appendChild(option);
      });
      methodField.appendChild(wildcardMethod);
    } else {
      var fixedMethod = document.createElement("span");
      fixedMethod.className = "method-value";
      fixedMethod.textContent = String(route.method || "").toUpperCase();
      methodField.appendChild(fixedMethod);
    }
    fields.appendChild(methodField);

    var pathFieldset = document.createElement("fieldset");
    pathFieldset.className = "fieldset";
    var legend = document.createElement("legend");
    legend.textContent = "Pfad-Parameter";
    pathFieldset.appendChild(legend);

    var pathParamsContainer = document.createElement("div");
    pathFieldset.appendChild(pathParamsContainer);

    var preview = document.createElement("p");
    preview.className = "url-preview";
    preview.textContent = "Aufgerufener Pfad: ";
    var previewCode = document.createElement("code");
    preview.appendChild(previewCode);
    pathFieldset.appendChild(preview);
    fields.appendChild(pathFieldset);

    var pathInputs = [];
    var wildcardInput = null;

    function buildRequestPath() {
      var result = route.path;
      pathInputs.forEach(function (item) {
        result = result.split("{" + item.name + "}").join(encodeURIComponent(item.input.value));
      });
      if (wildcardInput) {
        var rest = wildcardInput.value.split("/").map(encodeURIComponent).join("/");
        result = result.replace("*", rest);
      }
      return result;
    }

    function updatePreview() {
      previewCode.textContent = buildRequestPath();
    }

    if (paramNames.length === 0) {
      var none = document.createElement("span");
      none.className = "empty";
      none.textContent = "Diese Route hat keine Pfad-Parameter.";
      pathParamsContainer.appendChild(none);
    } else {
      paramNames.forEach(function (name, paramIndex) {
        var input = document.createElement("input");
        input.type = "text";
        input.id = "path-param-" + index + "-" + paramIndex;
        input.autocomplete = "off";
        input.spellcheck = false;
        input.placeholder = name === "*" ? "rest/pfad" : name;
        input.addEventListener("input", updatePreview);
        if (name === "*") {
          wildcardInput = input;
        } else {
          pathInputs.push({ name: name, input: input });
        }

        var row = document.createElement("div");
        row.className = "param-row";
        var label = document.createElement("label");
        label.htmlFor = input.id;
        label.textContent = name === "*" ? "* (Restpfad)" : name;
        row.appendChild(label);
        row.appendChild(input);
        pathParamsContainer.appendChild(row);
      });
    }

    var queryInput = createTextarea("query-input-" + index, 2, "name=wert&limit=20");
    fields.appendChild(createField("Query-Parameter", queryInput));

    var headersInput = createTextarea("headers-input-" + index, 3, "Content-Type: application/json");
    fields.appendChild(createField("Request-Header", headersInput));

    var bearerInput = document.createElement("input");
    bearerInput.type = "password";
    bearerInput.id = "bearer-token-" + index;
    bearerInput.autocomplete = "off";
    bearerInput.spellcheck = false;
    bearerInput.placeholder = "Token für Authorization: Bearer …";
    fields.appendChild(createField("Bearer-Token", bearerInput));

    var tokenHint = document.createElement("p");
    tokenHint.className = "hint";
    tokenHint.textContent = "Optionaler Token nur für diesen Endpunkt. Er überschreibt den globalen Authorize-Token und wird nicht gespeichert.";
    fields.appendChild(tokenHint);

    var bodyInput = createTextarea("body-input-" + index, 6, "{ }");
    fields.appendChild(createField("JSON-Request-Body", bodyInput));

    var actions = document.createElement("div");
    actions.className = "actions";
    var executeButton = document.createElement("button");
    executeButton.type = "button";
    executeButton.className = "execute-button";
    executeButton.textContent = "Execute";
    executeButton.disabled = true;
    actions.appendChild(executeButton);
    fields.appendChild(actions);
    tester.appendChild(fields);

    var errorElement = document.createElement("p");
    errorElement.className = "error";
    errorElement.setAttribute("role", "alert");
    errorElement.hidden = true;
    tester.appendChild(errorElement);

    var responsePanel = document.createElement("section");
    responsePanel.className = "response";
    responsePanel.setAttribute("aria-live", "polite");
    responsePanel.hidden = true;

    var responseHead = document.createElement("div");
    responseHead.className = "response-head";

    var statusWrap = document.createElement("div");
    var statusLabel = document.createElement("span");
    statusLabel.className = "field-label";
    statusLabel.textContent = "HTTP-Status";
    var responseStatus = document.createElement("strong");
    statusWrap.appendChild(statusLabel);
    statusWrap.appendChild(responseStatus);

    var timeWrap = document.createElement("div");
    var timeLabel = document.createElement("span");
    timeLabel.className = "field-label";
    timeLabel.textContent = "Antwortzeit";
    var responseTime = document.createElement("strong");
    timeWrap.appendChild(timeLabel);
    timeWrap.appendChild(responseTime);

    responseHead.appendChild(statusWrap);
    responseHead.appendChild(timeWrap);
    responsePanel.appendChild(responseHead);

    var headersTitle = document.createElement("h3");
    headersTitle.textContent = "Response-Header";
    responsePanel.appendChild(headersTitle);
    var responseHeaders = document.createElement("pre");
    responsePanel.appendChild(responseHeaders);

    var bodyTitle = document.createElement("h3");
    bodyTitle.textContent = "Response-Body";
    responsePanel.appendChild(bodyTitle);
    var responseBody = document.createElement("pre");
    responsePanel.appendChild(responseBody);

    tester.appendChild(responsePanel);
    body.appendChild(tester);
    entry.appendChild(body);

    var state = {
      triedOut: false
    };

    function hideResponse() {
      responsePanel.hidden = true;
      errorElement.hidden = true;
      errorElement.textContent = "";
      responseStatus.textContent = "";
      responseTime.textContent = "";
      responseHeaders.textContent = "";
      responseBody.textContent = "";
    }

    function showError(message) {
      responsePanel.hidden = true;
      errorElement.textContent = message;
      errorElement.hidden = false;
    }

    function showResponse(response, bodyText, elapsed) {
      errorElement.hidden = true;
      errorElement.textContent = "";
      responseStatus.textContent = response.status + " " + response.statusText;
      responseTime.textContent = (elapsed < 100 ? elapsed.toFixed(1) : elapsed.toFixed(0)) + " ms";

      var headerLines = [];
      response.headers.forEach(function (value, name) {
        headerLines.push(name + ": " + value);
      });
      responseHeaders.textContent = headerLines.join("\n");
      responseBody.textContent = bodyText;
      responsePanel.hidden = false;
    }

    tryButton.addEventListener("click", function () {
      state.triedOut = true;
      tryButton.hidden = true;
      fields.hidden = false;
      executeButton.disabled = false;
      updatePreview();
    });

    executeButton.addEventListener("click", async function () {
      if (!state.triedOut || executeButton.disabled) {
        return;
      }

      var method = wildcardMethod ? wildcardMethod.value : route.method;
      var headerMap = new Headers();
      try {
        parseHeaderLines(headersInput.value).forEach(function (pair) {
          headerMap.append(pair[0], pair[1]);
        });
      } catch (err) {
        showError(err.message);
        return;
      }

      var token = bearerInput.value.trim() || globalBearerToken;
      if (token) {
        headerMap.set("Authorization", "Bearer " + token);
      }

      var bodyText = bodyInput.value;
      var hasBody = bodyText.trim() !== "";
      if (hasBody && (method === "GET" || method === "HEAD")) {
        showError(method + "-Anfragen können keinen Request-Body enthalten.");
        return;
      }
      if (hasBody && !headerMap.has("Content-Type")) {
        headerMap.set("Content-Type", "application/json");
      }

      var query = queryInput.value.trim();
      if (query.charAt(0) === "?") {
        query = query.slice(1);
      }
      var target = buildRequestPath() + (query ? "?" + query : "");

      executeButton.disabled = true;
      executeButton.textContent = "Sende …";
      hideResponse();

      var started = performance.now();
      try {
        var response = await fetch(target, {
          method: method,
          headers: headerMap,
          body: hasBody ? bodyText : undefined,
          cache: "no-store",
          credentials: "omit",
          redirect: "follow"
        });
        var responseText = await response.text();
        var elapsed = performance.now() - started;
        showResponse(response, responseText, elapsed);
      } catch (err) {
        showError("Anfrage fehlgeschlagen: " + (err && err.message ? err.message : String(err)));
      } finally {
        executeButton.disabled = !state.triedOut;
        executeButton.textContent = "Execute";
      }
    });

    return entry;
  }

  function applyFilter() {
    var method = methodFilter.value.toUpperCase();
    var needle = routeFilter.value.trim().toLowerCase();
    var visible = 0;

    groups.forEach(function (group) {
      var groupVisible = 0;
      group.operations.forEach(function (operation) {
        var match = (!method || operation.dataset.method === method) &&
          (!needle || operation.dataset.search.indexOf(needle) !== -1);
        operation.hidden = !match;
        if (match) {
          groupVisible += 1;
          visible += 1;
        }
      });
      group.element.hidden = groupVisible === 0;
      if (groupVisible > 0 && (method || needle)) {
        group.element.open = true;
      }
    });

    routeEmpty.hidden = visible !== 0;
    routeCount.textContent = visible + (visible === 1 ? " Route" : " Routen");
  }

  function renderOperations() {
    routeList.textContent = "";
    operations = [];
    groups = [];

    var order = [];
    var bySource = {};
    routes.forEach(function (route, index) {
      var source = String(route.source || "").trim();
      var key = source ? source.toUpperCase() : "SONSTIGE";
      if (!bySource[key]) {
        bySource[key] = [];
        order.push(key);
      }
      bySource[key].push({ route: route, index: index, source: source });
    });

    order.forEach(function (key) {
      var group = document.createElement("details");
      group.className = "tag-group";
      group.open = true;

      var summary = document.createElement("summary");
      summary.className = "tag-summary";
      summary.title = "Bereich aufklappen";

      var title = document.createElement("span");
      title.className = "tag-title";
      title.textContent = groupLabel(key);

      var chevron = document.createElement("span");
      chevron.className = "chevron";
      chevron.setAttribute("aria-hidden", "true");
      chevron.textContent = "▾";

      summary.appendChild(title);
      summary.appendChild(chevron);
      group.appendChild(summary);

      var list = document.createElement("div");
      list.className = "route-list";
      group.appendChild(list);

      var groupOperations = [];
      bySource[key].forEach(function (item) {
        var operation = buildOperation(item.route, item.index);
        operation.dataset.group = key;
        groupOperations.push(operation);
        operations.push(operation);
        list.appendChild(operation);
      });

      groups.push({ element: group, operations: groupOperations });
      routeList.appendChild(group);
    });

    applyFilter();
  }

  routeFilter.addEventListener("input", applyFilter);
  methodFilter.addEventListener("change", applyFilter);

  renderOperations();
})();
