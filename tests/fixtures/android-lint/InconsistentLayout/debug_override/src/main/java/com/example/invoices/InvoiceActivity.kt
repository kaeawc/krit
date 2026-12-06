package com.example.invoices

import android.app.Activity
import android.os.Bundle
import android.view.View

class InvoiceActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_invoice)
        findViewById<View>(R.id.invoice_total)
    }
}
