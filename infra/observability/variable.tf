# variable.tf

variable "project_id" {
  type        = string
  description = "Project id from google cloud"
}

variable "region" {
  type        = string
  description = "Project deployed"
}

variable "alert_emails" {
  type        = list(string)
  description = "Adresses qui reçoivent les alertes. Vide : les alertes existent et se voient dans la console, sans envoi."
  default     = []
}

variable "billing_account" {
  type        = string
  description = "Id du compte de facturation qui porte le budget (sans le préfixe billingAccounts/)"
}

variable "monthly_budget" {
  type        = number
  description = "Budget mensuel du projet, dans la devise du compte de facturation"
}
