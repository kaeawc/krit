package fixtures.negative.slacklint

import android.annotation.SuppressLint
import android.os.Parcel
import android.os.Parcelable
import com.thirdparty.LibraryModel
import java.io.Serializable
import kotlinx.parcelize.Parcelize

// Implements Parcelable too.
class Both(val id: Int) : Serializable, Parcelable {
    override fun describeContents(): Int = 0

    override fun writeToParcel(dest: Parcel, flags: Int) = dest.writeInt(id)
}

@Parcelize
data class Parceled(val id: Int) : Parcelable, Serializable

abstract class ParcelableBase : Parcelable

// Parcelable through a source supertype.
abstract class ParcelableChild : ParcelableBase(), Serializable

// A library supertype might be Parcelable, so the rule abstains.
class Wrapped : LibraryModel(), Serializable

// Serializable by inheritance only: not reported.
class Inherited : ParcelableChild()

interface Marker : Serializable

enum class Color : Serializable { RED, GREEN }

class Failure(message: String) : Exception(message)

// kotlinx.serialization's annotation is not the interface.
@kotlinx.serialization.Serializable
data class Dto(val id: Int)

@SuppressLint("SerializableUsage")
class LintSuppressed : Serializable

@Suppress("SerializableUsage")
class KotlinSuppressed : Serializable

// class InComment : Serializable
val text = "class InString : Serializable"
