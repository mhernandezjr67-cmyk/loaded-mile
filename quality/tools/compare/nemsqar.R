# Works out the measures with nemsqar (https://cran.r-project.org/package=nemsqar) for
# the tables that "go run ./tools/compare make" wrote, one line for each chart counted.
suppressPackageStartupMessages(library(nemsqar))
dir <- commandArgs(trailingOnly = TRUE)[1]
options(cli.default_handler = function(...) invisible(NULL))
codes <- function(name, times = character(), numbers = character()) {
  t <- read.csv(file.path(dir, paste0(name, ".csv")), colClasses = "character", na.strings = "")
  for (n in times) t[[n]] <- as.POSIXct(t[[n]], tz = "UTC")
  for (n in numbers) t[[n]] <- as.numeric(t[[n]])
  t
}
patient <- codes("patient", numbers = "age")
response <- codes("response")
arrest <- codes("arrest")
situation <- codes("situation")
injury <- codes("injury", numbers = "feet")
exam <- codes("exam", numbers = "weight")
disposition <- codes("disposition")
said <- function(x, words) { y <- words[x]; ifelse(is.na(x), NA, unname(y)) }
vitals <- codes("vitals", "at", c("sbp", "dbp", "hr", "spo2", "rr", "etco2", "glucose", "gcs", "pain"))
# nemsqar knows the stroke fields by their words only
vitals$strokeresult <- said(vitals$strokeresult, c("3329001" = "Negative", "3329003" = "Non-Conclusive", "3329005" = "Positive"))
vitals$strokescale <- said(vitals$strokescale, c("3330001" = "Cincinnati Prehospital Stroke Scale (CPSS)", "3330009" = "NIH Stroke Scale (NIHSS)"))
medications <- codes("medications")
procedures <- codes("procedures", "at", "attempts")
airway <- codes("airway", "at")
names(procedures)[2] <- "p_at"
names(airway)[2] <- "a_at"

out <- list()
keep <- function(measure, population, col) {
  p <- population
  if (nrow(p) == 0) return(invisible())
  met <- as.logical(p[[col]])
  met[is.na(met)] <- FALSE
  out[[length(out) + 1]] <<- data.frame(measure = measure, id = p$id, met = met)
}
P <- patient; R <- response; S <- situation; V <- vitals; D <- disposition; M <- medications; K <- procedures

r <- stroke_01_population(patient_scene_table = P, response_table = R, situation_table = S, vitals_table = V, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, esituation_11_col = primary, esituation_12_col = second, evitals_23_col = gcs, evitals_26_col = avpu, evitals_29_col = strokeresult, evitals_30_col = strokescale)
keep("Stroke-01", r$initial_population, "STROKE_SCALE")
r <- hypoglycemia_01_population(patient_scene_table = P, response_table = R, situation_table = S, vitals_table = V, medications_table = M, procedures_table = K, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, esituation_11_col = primary, esituation_12_col = second, evitals_18_col = glucose, evitals_23_col = gcs, evitals_26_col = avpu, emedications_03_col = med, eprocedures_03_col = proc)
keep("Hypoglycemia-01", r$initial_population, "TREATMENT")
r <- seizure_02_population(patient_scene_table = P, response_table = R, situation_table = S, medications_table = M, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, esituation_11_col = primary, esituation_12_col = second, emedications_03_col = med)
keep("Seizure-02", r$initial_population, "BENZO_MED")
r <- asthma_01_population(patient_scene_table = P, response_table = R, situation_table = S, medications_table = M, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, esituation_11_col = primary, esituation_12_col = second, emedications_03_col = med)
keep("Asthma-01", r$initial_population, "beta_agonist_check")
r <- respiratory_01_population(patient_scene_table = P, response_table = R, situation_table = S, vitals_table = V, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, esituation_11_col = primary, esituation_12_col = second, evitals_12_col = spo2, evitals_14_col = rr)
keep("Respiratory-01", r$initial_population, "VITALS_CHECK")
r <- respiratory_02_population(patient_scene_table = P, response_table = R, vitals_table = V, medications_table = M, procedures_table = K, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, evitals_12_col = spo2, emedications_03_col = med, eprocedures_03_col = proc)
keep("Respiratory-02", r$initial_population, "OXYGEN")
r <- syncope_01_population(patient_scene_table = P, response_table = R, situation_table = S, vitals_table = V, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, esituation_09_col = symptom, esituation_10_col = symptoms, esituation_11_col = primary, esituation_12_col = second, evitals_04_col = ecg)
keep("Syncope-01", r$initial_population, "ECG_PERFORMED")
r <- tbi_01_population(patient_scene_table = P, response_table = R, situation_table = S, disposition_table = D, vitals_table = V, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, esituation_11_col = primary, esituation_12_col = second, transport_disposition_col = transport, evitals_06_col = sbp, evitals_12_col = spo2, evitals_16_col = etco2, evitals_23_col = gcs, evitals_26_col = avpu)
keep("TBI-01", r$initial_population, "VITALS_CHECK")
r <- trauma_01_population(patient_scene_table = P, response_table = R, situation_table = S, disposition_table = D, vitals_table = V, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, esituation_02_col = injured, eresponse_05_col = service, evitals_23_col = gcs, evitals_26_col = avpu, evitals_27_col = pain, edisposition_28_col = eval, transport_disposition_col = transport)
keep("Trauma-01", r$initial_population, "PAIN_SCALE")
r <- trauma_03_population(patient_scene_table = P, response_table = R, situation_table = S, disposition_table = D, vitals_table = V, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, esituation_02_col = injured, eresponse_05_col = service, evitals_01_col = at, evitals_27_col = pain, evitals_27_initial_col = NULL, evitals_27_last_col = NULL, edisposition_28_col = eval, transport_disposition_col = transport)
keep("Trauma-03", r$initial_population, "PAIN_SCALE")
r <- trauma_04_population(patient_scene_table = P, response_table = R, situation_table = S, disposition_table = D, vitals_table = V, exam_table = exam, procedures_table = K, injury_table = injury, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, esituation_02_col = injured, eresponse_05_col = service, eresponse_10_col = delay, transport_disposition_col = transport, edisposition_02_col = facility, trauma_center_facility_IDs = c("TRAUMA"), evitals_06_col = sbp, evitals_10_col = hr, evitals_12_col = spo2, evitals_14_col = rr, evitals_15_col = effort, evitals_21_col = motor, eexam_16_col = limb, eexam_20_col = neuro, eexam_23_col = lung, eexam_25_col = chest, eprocedures_03_col = proc, einjury_01_col = cause, einjury_03_col = high, einjury_04_col = moderate, einjury_09_col = feet)
for (n in c("population_65", "population_10_64", "population_10")) keep("Trauma-04", r[[n]], "TRAUMA_CENTER")
r <- trauma_08_population(patient_scene_table = P, response_table = R, situation_table = S, disposition_table = D, vitals_table = V, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, esituation_02_col = injured, eresponse_05_col = service, transport_disposition_col = transport, evitals_06_col = sbp, evitals_14_col = rr, evitals_23_col = gcs)
keep("Trauma-08", r$initial_population, "VITALS")
r <- trauma_14_population(patient_scene_table = P, response_table = R, situation_table = S, disposition_table = D, vitals_table = V, exam_table = exam, procedures_table = K, injury_table = injury, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, esituation_02_col = injured, eresponse_05_col = service, eresponse_10_col = delay, transport_disposition_col = transport, edisposition_24_col = alert, evitals_06_col = sbp, evitals_10_col = hr, evitals_12_col = spo2, evitals_14_col = rr, evitals_15_col = effort, evitals_21_col = motor, eexam_16_col = limb, eexam_20_col = neuro, eexam_23_col = lung, eexam_25_col = chest, eprocedures_03_col = proc, einjury_01_col = cause, einjury_03_col = high, einjury_04_col = moderate, einjury_09_col = feet)
keep("Trauma-14", r$population_65, "TRAUMA_ALERT_65")
keep("Trauma-14", r$population_10_64, "TRAUMA_ALERT_10_64")
keep("Trauma-14", r$population_10, "TRAUMA_ALERT_10_64")
r <- pediatrics_03b_population(patient_scene_table = P, response_table = R, exam_table = exam, medications_table = M, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, eexam_01_col = weight, eexam_02_col = length, emedications_03_col = med, emedications_04_col = route)
keep("Pediatrics-03b", r$initial_population, "DOCUMENTED_WEIGHT")
r <- airway_01_population(patient_scene_table = P, response_table = R, arrest_table = arrest, procedures_table = K, vitals_table = V, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, earrest_01_col = arrest, eresponse_05_col = service, evitals_01_col = at, evitals_06_col = sbp, evitals_12_col = spo2, eprocedures_01_col = p_at, eprocedures_02_col = before, eprocedures_03_col = proc, eprocedures_05_col = attempts, eprocedures_06_col = success)
keep("Airway-01", r$total_population, "numerator_1")
r <- airway_05_population(patient_scene_table = P, response_table = R, arrest_table = arrest, procedures_table = K, vitals_table = V, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, earrest_01_col = arrest, eresponse_05_col = service, evitals_01_col = at, evitals_12_col = spo2, eprocedures_01_col = p_at, eprocedures_02_col = before, eprocedures_03_col = proc)
keep("Airway-05", r$total_population, "numerator")
r <- airway_18_population(patient_scene_table = P, response_table = R, procedures_table = K, vitals_table = V, airway_table = airway, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, eprocedures_01_col = p_at, eprocedures_02_col = before, eprocedures_03_col = proc, eprocedures_06_col = success, eairway_02_col = a_at, eairway_04_col = how, evitals_01_col = at, evitals_16_col = etco2)
keep("Airway-18", r$total_population, "NUMERATOR")
r <- safety_01_population(patient_scene_table = P, response_table = R, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, eresponse_24_col = toscene)
keep("Safety-01", r$initial_population, "NO_LS_CHECK")
r <- safety_02_population(patient_scene_table = P, response_table = R, disposition_table = D, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, edisposition_18_col = mode, edisposition_28_col = eval, transport_disposition_col = transport)
keep("Safety-02", r$initial_population, "NO_LS_CHECK")
r <- safety_04_population(patient_scene_table = P, response_table = R, arrest_table = arrest, injury_table = injury, procedures_table = K, disposition_table = D, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, earrest_01_col = arrest, einjury_03_col = high, eprocedures_03_col = proc, edisposition_14_col = position, transport_disposition_col = transport)
keep("Safety-04", r$peds, "CAR_SEAT")
r <- ttr_01_population(patient_scene_table = P, response_table = R, disposition_table = D, vitals_table = V, arrest_table = arrest, erecord_01_col = id, epatient_15_col = age, epatient_16_col = unit, eresponse_05_col = service, transport_disposition_col = transport, earrest_01_col = arrest, evitals_06_col = sbp, evitals_07_col = dbp, evitals_10_col = hr, evitals_12_col = spo2, evitals_14_col = rr, evitals_23_col = gcs, evitals_26_col = avpu)
keep("TTR-01", r$total_population, "VITALS")
write.csv(do.call(rbind, out), file.path(dir, "theirs.csv"), row.names = FALSE)
