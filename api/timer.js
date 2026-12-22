(function () {
  "use strict";

  var occurrences = {};
  try {
    occurrences = JSON.parse(document.getElementById("timer-data").textContent || "{}");
  } catch (err) {
    occurrences = {};
  }

  var details = document.getElementById("day-details");
  var detailsTitle = document.getElementById("day-details-title");
  var detailsList = document.getElementById("day-details-list");
  var closeButton = document.getElementById("day-details-close");
  var controls = document.getElementById("timer-controls");
  var selectedDay = null;

  var monthNames = [
    "Januar", "Februar", "März", "April", "Mai", "Juni",
    "Juli", "August", "September", "Oktober", "November", "Dezember"
  ];

  function formatGermanDate(key) {
    var parts = String(key || "").split("-");
    if (parts.length !== 3) {
      return key || "";
    }
    var monthIndex = parseInt(parts[1], 10) - 1;
    return parseInt(parts[2], 10) + ". " + (monthNames[monthIndex] || parts[1]) + " " + parts[0];
  }

  function hideDetails() {
    if (selectedDay) {
      selectedDay.classList.remove("is-selected");
      selectedDay.setAttribute("aria-expanded", "false");
      selectedDay = null;
    }
    details.hidden = true;
  }

  function showDetails(button) {
    var date = button.getAttribute("data-date") || "";
    var names = occurrences[date] || [];
    if (selectedDay && selectedDay !== button) {
      selectedDay.classList.remove("is-selected");
      selectedDay.setAttribute("aria-expanded", "false");
    }
    selectedDay = button;
    selectedDay.classList.add("is-selected");
    selectedDay.setAttribute("aria-expanded", "true");

    detailsTitle.textContent = formatGermanDate(date);
    detailsList.textContent = "";
    if (names.length === 0) {
      var empty = document.createElement("li");
      empty.className = "day-details-empty";
      empty.textContent = "Keine Timer an diesem Tag.";
      detailsList.appendChild(empty);
    } else {
      names.forEach(function (name) {
        var item = document.createElement("li");
        // Tagesdetails zeigen ausschließlich die Timernamen, keine Uhrzeiten.
        item.textContent = name;
        detailsList.appendChild(item);
      });
    }
    details.hidden = false;
  }

  var dayButtons = document.querySelectorAll(".day[data-date]");
  dayButtons.forEach(function (button) {
    button.addEventListener("click", function () {
      showDetails(button);
    });
  });

  if (closeButton) {
    closeButton.addEventListener("click", hideDetails);
  }

  if (controls) {
    var selects = controls.querySelectorAll("select");
    selects.forEach(function (select) {
      select.addEventListener("change", function () {
        if (typeof controls.requestSubmit === "function") {
          controls.requestSubmit();
        } else {
          controls.submit();
        }
      });
    });
  }
})();
