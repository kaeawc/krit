package com.example

import androidx.window.embedding.DividerAttributes
import androidx.window.embedding.EmbeddingAnimationParams

class Builders {
    fun build(existing: DividerAttributes.FixedDividerAttributes) {
        DividerAttributes.FixedDividerAttributes.Builder().setWidthDp(1)
        val builder = DividerAttributes.FixedDividerAttributes.Builder(existing)
        builder.build()
        EmbeddingAnimationParams.Builder().setOpenAnimation(EmbeddingAnimationParams.AnimationSpec.DEFAULT)
    }
}
